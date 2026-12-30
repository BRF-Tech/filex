package mountfs

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/sealedspool"
)

// The local copy of a file being written (content.go), and what of it may lie
// on this computer's disk.
//
// A plain folder's file is spooled as it is. One of an end-to-end encrypted
// folder whose key this process has is never on the disk in the clear: the copy
// is a sealedspool.File, what is uploaded is the folder's own encrypted file,
// and so is what stays here when it cannot be uploaded (keep).

// Sealed is an end-to-end encrypted folder whose key this process has. The
// encryption is not in here: only programs on a person's computer may decrypt
// (internal/e2edecrypt), and this package has nothing to do with keys.
type Sealed interface {
	// UploadContent is cliclient's UploadTo of size bytes read from r, which it
	// encrypts for the folder first. Its answer names the content's size.
	UploadContent(ctx context.Context, r io.Reader, size int64, destDir cliclient.RemotePath, name, expect string) ([]byte, error)
	// Keep writes the size bytes of r into dir, an empty folder of this
	// computer, encrypted, with everything `filex decrypt` needs to open them as
	// name.
	Keep(dir, name string, r io.Reader, size int64) error
	// ReadKept writes to w what Keep was given for dir. It fails when the folder
	// has got another key since.
	ReadKept(dir string, w io.Writer) error
	// Root is the folder's path on the server.
	Root() string
	// HidesNames: the names in the folder are encrypted too, and none of them
	// is written on this computer's disk.
	HidesNames() bool
}

// bytesAt is what is written to: a plain file or a sealed one.
type bytesAt interface {
	io.ReaderAt
	io.WriterAt
	Truncate(size int64) error
}

type spool struct {
	bytesAt
	discard func()
	// name is a path an upload can open a plain copy by, until discard.
	name string
	// folder is the encrypted folder a sealed copy belongs to, else nil.
	folder Sealed
	// id is what a record of it goes by (journal.go), "" when there can be none,
	// and key what a sealed one opens with again.
	id  string
	key []byte
}

// sync has its bytes on the disk.
func (s *spool) sync() error {
	if d, ok := s.bytesAt.(interface{ Sync() error }); ok {
		return d.Sync()
	}
	return nil
}

// index is what a sealed one needs besides its key to be read again.
func (s *spool) index() []byte {
	if d, ok := s.bytesAt.(*sealedspool.File); ok {
		return d.Index()
	}
	return nil
}

// newSpool makes the local copy of the file at p, empty.
func (f *FS) newSpool(p string) (*spool, error) {
	var folder Sealed
	if f.cfg.Sealed != nil {
		remote, _ := f.remoteOf(p)
		folder = f.cfg.Sealed(remote)
	}
	id, file, err := "", (*os.File)(nil), errors.New("no folder")
	if home := f.home(); home != nil {
		id, file, err = home.New()
	}
	if err != nil {
		id = ""
		if file, err = os.CreateTemp(f.cfg.SpoolDir, "filex-mount-*"); err != nil {
			return nil, err
		}
	}
	discard := func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}
	if folder == nil {
		return &spool{bytesAt: file, name: file.Name(), id: id, discard: discard}, nil
	}
	sealed, key, err := sealedspool.Create(file)
	if err != nil {
		discard()
		return nil, err
	}
	return &spool{bytesAt: sealed, folder: folder, id: id, key: key, discard: func() {
		sealed.Discard()
		clear(key)
	}}, nil
}
