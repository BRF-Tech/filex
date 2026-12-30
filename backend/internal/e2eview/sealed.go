package e2eview

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// Sealed is one unlocked folder, for a caller that has a file's content on this
// computer: it is uploaded, and written to this computer's disk, encrypted.
// It is what mountfs asks of an encrypted folder.
type Sealed interface {
	// UploadContent is View's, and never uploads anything unencrypted: it
	// refuses a destDir that is not in an unlocked folder.
	UploadContent(ctx context.Context, r io.Reader, size int64, destDir cliclient.RemotePath, name, expect string) ([]byte, error)
	// Seal writes the size bytes of r to w as a file of the folder, under a
	// file key of its own each time. After Lock it is a *LockedError.
	Seal(w io.Writer, r io.Reader, size int64) error
	// KeyFile is the folder's key file as it was when the folder was last unlocked:
	// with it and the password of then, `filex decrypt --marker` opens what
	// Seal wrote, whatever has become of the folder since.
	KeyFile() []byte
	// Keep writes the size bytes of r into dir, an empty folder of this
	// computer, with everything `filex decrypt` needs to open them as name: the
	// key file, the sealed file and, in a folder whose names are encrypted, its
	// stored name (a long one with its sidecar).
	Keep(dir, name string, r io.Reader, size int64) error
	// ReadKept writes to w the content Keep was given for dir. After a change of
	// the folder's key it fails; ReadKept, the function, takes the former
	// password.
	ReadKept(dir string, w io.Writer) error
	// Root is the folder's path on the server.
	Root() string
	// HidesNames: the names in the folder are encrypted too, so none of them
	// belongs in the name of dir, or anywhere else on this disk.
	HidesNames() bool
}

type sealed struct {
	view   *View
	folder *Folder
	root   string // as it was, to name in an error
}

// Sealed is the unlocked folder that remote is, or lies in; nil when there is
// none, for a locked folder too.
func (v *View) Sealed(remote string) Sealed {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil
	}
	p, _ := v.known(rp)
	if p.folder == nil {
		return nil
	}
	return sealed{v, p.folder, p.root.String()}
}

// now is the folder as it is unlocked by now.
func (s sealed) now() *Folder {
	f := s.folder.now()
	if rp, err := cliclient.ParseRemotePath(s.root); err == nil && f.locked() {
		if p, _ := s.view.known(rp); p.folder != nil && *p.root == rp {
			return p.folder // it was locked in between
		}
	}
	return f
}

func (s sealed) UploadContent(ctx context.Context, r io.Reader, size int64, destDir cliclient.RemotePath, name, expect string) ([]byte, error) {
	p, err := s.view.mayWrite(ctx, destDir, name)
	if err != nil {
		return nil, err
	}
	if p.folder == nil {
		if p.root != nil {
			return nil, &LockedError{Root: p.root.String()}
		}
		return nil, ErrNotThere
	}
	return s.view.upload(ctx, p, r, size, destDir, name, expect)
}

func (s sealed) Seal(w io.Writer, r io.Reader, size int64) error {
	return s.now().seal(s.root, w, r, size)
}

func (s sealed) KeyFile() []byte { return slices.Clone(s.now().marker) }

func (s sealed) Root() string { return s.root }

func (s sealed) ReadKept(dir string, w io.Writer) error { return s.now().readKept(s.root, dir, w) }

// ReadKept writes to w the content Sealed.Keep was given for dir, with the
// secret its folder had then. The errors are Open's, or e2edecrypt.ErrContent.
func ReadKept(dir string, s Secret, w io.Writer) error {
	marker, err := os.ReadFile(filepath.Join(dir, e2edecrypt.MarkerName))
	if err != nil {
		return err
	}
	f, err := Open(marker, s)
	if err != nil {
		return err
	}
	defer f.lock()
	return f.readKept("", dir, w)
}

// readKept finds the one encrypted file in dir, whatever its name is there.
func (f *Folder) readKept(root, dir string, w io.Writer) error {
	fmk, previous, err := f.key(root)
	if err != nil {
		return err
	}
	defer clear(fmk)
	defer clear(previous)
	all, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, one := range all {
		if !one.Type().IsRegular() || one.Name() == e2edecrypt.MarkerName {
			continue
		}
		file, err := os.Open(filepath.Join(dir, one.Name()))
		if err != nil {
			return err
		}
		r := bufio.NewReader(file)
		if head, _ := r.Peek(len(e2edecrypt.MagicPrefix)); e2edecrypt.HasMagic(head) {
			err = e2edecrypt.DecryptFileStream(w, r, fmk, previous)
			return errors.Join(err, file.Close())
		}
		_ = file.Close() // a sidecar
	}
	return fmt.Errorf("%s has no encrypted file in it: %w", dir, os.ErrNotExist)
}

func (s sealed) HidesNames() bool { return s.now().sealed != nil }

func (s sealed) Keep(dir, name string, r io.Reader, size int64) error {
	// One folder for all of it: the key file has to fit what is sealed.
	folder := s.now()
	as, err := folder.names.kept(name)
	if err != nil {
		return err
	}
	put := func(name string, write func(io.Writer) error) error {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		return errors.Join(write(f), f.Sync(), f.Close())
	}
	text := func(b string) func(io.Writer) error {
		return func(w io.Writer) error { _, err := io.WriteString(w, b); return err }
	}
	if err := put(e2edecrypt.MarkerName, text(string(folder.marker))); err != nil {
		return err
	}
	if as.sidecar != "" {
		if err := put(as.sidecar, text(as.content)); err != nil {
			return err
		}
	}
	return put(as.name, func(w io.Writer) error { return folder.seal(s.root, w, r, size) })
}
