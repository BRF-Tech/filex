// Package e2etest runs the tests of `filex mount` a second time in an
// end-to-end encrypted folder: FILEX_MOUNT_TEST_E2E=1 makes the whole of the
// test server's docs:// one, FILEX_MOUNT_TEST_E2E=2 one whose names are
// encrypted too. A program at the mount, and a test that asks what the server
// has, see the same as without it.
package e2etest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Env is the variable: 1 or 2, the folder's level.
const Env = "FILEX_MOUNT_TEST_E2E"

// Password opens the folder.
const Password = "a password for all of docs"

// On reports whether this is the second run.
func On() bool { return os.Getenv(Env) == "1" || os.Getenv(Env) == "2" }

// HidesNames: and its names are encrypted.
func HidesNames() bool { return os.Getenv(Env) == "2" }

// Skip is for a test that cannot be about an encrypted folder.
func Skip(t *testing.T, why string) {
	t.Helper()
	if On() {
		t.Skip("not in an encrypted folder: " + why)
	}
}

var made = sync.OnceValues(func() (*e2edecrypt.Created, error) {
	return e2edecrypt.CreateFolder(Password, e2edecrypt.CreateOptions{EncryptNames: os.Getenv(Env) == "2"})
})

// Folder is docs://, encrypted. nil, it is not, and everything passes through.
type Folder struct {
	drv  storage.Driver
	keys *e2edecrypt.Keys
}

// In makes the storage's root an encrypted folder, when this is the second run.
func In(t *testing.T, drv storage.Driver) *Folder {
	t.Helper()
	if !On() {
		return nil
	}
	c, err := made()
	if err == nil {
		err = drv.(storage.Writer).Write(context.Background(), e2edecrypt.MarkerName, bytes.NewReader(c.Marker), int64(len(c.Marker)))
	}
	if err != nil {
		t.Fatal(err)
	}
	return &Folder{drv: drv, keys: c.Keys}
}

// clients is the connection behind each view View made.
var clients sync.Map

// View is c with docs:// unlocked.
func (f *Folder) View(t *testing.T, c cliclient.Server, tmp string) *e2eview.View {
	t.Helper()
	v := e2eview.New(c, e2eview.Config{TempDir: tmp})
	if _, err := v.Unlock(context.Background(), "docs://", e2eview.Secret{Password: Password}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	clients.Store(v, c)
	return v
}

// Conn is the connection of what a file system was given.
func Conn(s cliclient.Server) *cliclient.Client {
	if c, ok := clients.Load(s); ok {
		s = c.(cliclient.Server)
	}
	return s.(*cliclient.Client)
}

func (f *Folder) hides() bool { return f != nil && f.keys != nil && f.keys.Names != nil }

// own: the server's own files are at the storage's root under their names.
func own(p string) bool {
	first, _, _ := strings.Cut(strings.Trim(p, "/"), "/")
	return strings.HasPrefix(first, ".filex") || strings.HasPrefix(first, ".versions") || strings.HasPrefix(first, ".trash")
}

type entry struct {
	storage.Object
	name string
	id   []byte // a folder's own
}

func (f *Folder) list(dir string, id []byte) ([]entry, error) {
	all, err := f.drv.List(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	var out []entry
	for _, o := range all {
		e := entry{Object: o, name: path.Base(o.Path)}
		if f.hides() && !own(path.Join(dir, e.name)) {
			if e2edecrypt.ClassifyStoredName(e.name).Kind == e2edecrypt.KindSidecar {
				continue
			}
			stored := e.name
			plain, state := f.keys.Names.DecryptStoredName(stored, id, func(name string) ([]byte, bool) {
				b, err := f.raw(path.Join(dir, name))
				return b, err == nil
			})
			if state == e2edecrypt.NameDecrypted {
				e.name = plain
			}
			if o.Kind == storage.KindDirectory {
				e.id = f.keys.Names.EffectiveDirID(id, stored)
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func (f *Folder) raw(p string) ([]byte, error) {
	rc, err := f.drv.Read(context.Background(), p)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// At is where name is on the storage; name itself when nothing is there.
func (f *Folder) At(name string) string {
	if !f.hides() || own(name) {
		return name
	}
	at, id := "", f.keys.Names.RootID
	for _, part := range strings.Split(strings.Trim(name, "/"), "/") {
		all, _ := f.list(at, id)
		found := false
		for _, e := range all {
			if e.name == part {
				at, id, found = path.Join(at, path.Base(e.Path)), e.id, true
				break
			}
		}
		if !found {
			return name
		}
	}
	return at
}

// Read is the content of name; name itself is where drv has it, without a
// folder.
func (f *Folder) Read(drv storage.Driver, name string) ([]byte, error) {
	if f == nil {
		f = &Folder{drv: drv}
		return f.raw(name)
	}
	b, err := f.raw(f.At(name))
	if err != nil || bytes.HasPrefix(b, []byte("{")) {
		return b, err // the key file
	}
	var out bytes.Buffer
	if err := e2edecrypt.DecryptFileStream(&out, bytes.NewReader(b), f.keys.FMK, nil); err != nil {
		return nil, errors.Join(errors.New(name+" is not encrypted for the folder"), err)
	}
	return out.Bytes(), nil
}

// Walk calls fn with every file at dir and under it, by the name programs see.
// The key file is not one.
func (f *Folder) Walk(drv storage.Driver, dir string, fn func(name string)) error {
	if f == nil {
		f = &Folder{drv: drv}
	}
	var id []byte
	if f.hides() {
		id = f.keys.Names.RootID
	}
	return f.walk(dir, dir, id, fn)
}

func (f *Folder) walk(at, as string, id []byte, fn func(string)) error {
	all, err := f.list(at, id)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range all {
		name := path.Join(as, e.name)
		switch {
		case e.Kind == storage.KindDirectory:
			if err := f.walk(path.Join(at, path.Base(e.Path)), name, e.id, fn); err != nil {
				return err
			}
		case f.keys == nil || name != e2edecrypt.MarkerName:
			fn(name)
		}
	}
	return err
}

// Bytes is content as the storage holds it, for a test that writes there past
// filex.
func (f *Folder) Bytes(t *testing.T, content string) []byte {
	t.Helper()
	if f == nil {
		return []byte(content)
	}
	b, err := e2edecrypt.EncryptContent(f.keys.FMK, []byte(content), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Kept is the content of the one file that at, a path in the folder of what
// could not be saved, holds. In an encrypted folder at is a small encrypted
// folder itself, and is opened with the password as `filex decrypt` does.
func (f *Folder) Kept(t *testing.T, at, name string) string {
	t.Helper()
	if f != nil {
		out := filepath.Join(t.TempDir(), "decrypted")
		job, err := e2edecrypt.Open(at, e2edecrypt.OpenOptions{Out: out})
		if err != nil {
			t.Fatal(err)
		}
		defer job.Close()
		if err = job.Unlock(Password, false); err == nil {
			_, err = job.Run()
		}
		if err != nil {
			t.Fatal(err)
		}
		at = filepath.Join(out, name)
	}
	b, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// OnlyHeader: q, a request a test wrote down, reads the head of an encrypted
// file, which says the content's length, and none of the content.
func (f *Folder) OnlyHeader(q string) bool { return f != nil && strings.HasSuffix(q, "bytes=0-96") }

// Dirs makes dir and the folders over it. A server makes the ones an upload
// lacks by itself; one whose names are encrypted it cannot name.
func (f *Folder) Dirs(t *testing.T, srv cliclient.Server, dir cliclient.RemotePath) {
	t.Helper()
	if !f.hides() || dir.IsRoot() {
		return
	}
	f.Dirs(t, srv, dir.Dir())
	if _, err := srv.StatPath(context.Background(), dir.String()); err == nil {
		return
	}
	if _, err := srv.Mkdir(context.Background(), dir.String()); err != nil {
		t.Fatal(err)
	}
}
