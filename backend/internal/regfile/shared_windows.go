package regfile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

// block is what is read at a time.
const block = 1 << 20

// blocks is a file that is open only while a block of it is read. ⚠ To open it
// with FILE_SHARE_DELETE is not enough: that allows a rename and a deletion,
// but no other file may be renamed onto the name of one that is open, and that
// is how many programs save.
type blocks struct {
	name string
	fi   fs.FileInfo

	mu     sync.Mutex
	at     int64
	closed bool
	// Two of them, the last one used first: an upload hashes the next part
	// while it sends one.
	have [2]readBlock
}

type readBlock struct {
	off int64
	b   []byte
}

func openShared(name string) (Shared, error) {
	f, err := openToShare(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	s := &blocks{name: name, fi: fi}
	// A small file is opened once.
	b := make([]byte, min(block, fi.Size()))
	if _, err := io.ReadFull(f, b); err == nil && s.same(f) {
		s.have[0] = readBlock{0, b}
	}
	return s, nil
}

func (f *blocks) unchanged() error {
	r, err := openToShare(f.name)
	if err != nil {
		return err
	}
	defer r.Close()
	if !f.same(r) {
		return f.changed()
	}
	return nil
}

func openToShare(name string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_FILENAME_EXCED_RANGE) {
		// A long path, where only Go's own open makes one fit
		return openChecked(name, os.O_RDONLY, 0)
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	return checked(name, os.NewFile(uintptr(h), name), nil)
}

func (f *blocks) changed() error { return &fs.PathError{Op: "read", Path: f.name, Err: ErrChanged} }

// same reports whether r is still the file that was opened, as it was.
func (f *blocks) same(r *os.File) bool {
	fi, err := r.Stat()
	return err == nil && os.SameFile(fi, f.fi) && fi.Size() == f.fi.Size() && fi.ModTime().Equal(f.fi.ModTime())
}

// read answers the block that off is in. f.mu is held.
func (f *blocks) read(off int64) (readBlock, error) {
	start := off - off%block
	for i, h := range f.have {
		if h.b != nil && h.off == start {
			f.have[0], f.have[i] = f.have[i], f.have[0]
			return h, nil
		}
	}
	r, err := openToShare(f.name)
	if err != nil {
		return readBlock{}, err
	}
	defer r.Close()
	if !f.same(r) {
		return readBlock{}, f.changed()
	}
	b, n := f.have[1].b[:0], min(block, f.fi.Size()-start)
	if int64(cap(b)) < n {
		b = make([]byte, n)
	}
	b = b[:n]
	f.have[1] = readBlock{}
	if _, err := r.ReadAt(b, start); err == io.EOF || err == nil && !f.same(r) {
		return readBlock{}, f.changed()
	} else if err != nil {
		return readBlock{}, err
	}
	h := readBlock{start, b}
	f.have[0], f.have[1] = h, f.have[0]
	return h, nil
}

func (f *blocks) readAt(p []byte, off int64) (n int, err error) {
	if f.closed {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: fs.ErrClosed}
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "read", Path: f.name, Err: fs.ErrInvalid}
	}
	for n < len(p) {
		if off >= f.fi.Size() {
			return n, io.EOF
		}
		h, err := f.read(off)
		if err != nil {
			return n, err
		}
		c := copy(p[n:], h.b[off-h.off:])
		n, off = n+c, off+int64(c)
	}
	return n, nil
}

func (f *blocks) ReadAt(p []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readAt(p, off)
}

func (f *blocks) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.readAt(p, f.at)
	f.at += int64(n)
	if n > 0 && err == io.EOF {
		err = nil
	}
	return n, err
}

func (f *blocks) Seek(off int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch whence {
	case io.SeekCurrent:
		off += f.at
	case io.SeekEnd:
		off += f.fi.Size()
	}
	if off < 0 {
		return 0, &fs.PathError{Op: "seek", Path: f.name, Err: fs.ErrInvalid}
	}
	f.at = off
	return off, nil
}

func (f *blocks) Stat() (fs.FileInfo, error) { return f.fi, nil }

func (f *blocks) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed, f.have = true, [2]readBlock{}
	return nil
}
