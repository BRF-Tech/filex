// Package oslitter keeps the files an operating system writes for itself on
// every drive it sees - .DS_Store, ._*, Thumbs.db, desktop.ini - in memory, for
// as long as the drive is attached. They are of no use to anybody else, and
// one per folder and person would lie on the server for good.
//
// One that is on the server already is an ordinary file: whoever serves the
// drive asks the Store only for names the server does not have.
package oslitter

import (
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// fileMax and allMax bound one such file and all of them together.
	fileMax = 16 << 20
	allMax  = 256 << 20
)

// TrialPrefix begins the names a freshly attached drive is tried out with
// (internal/mountvia). ⚠ Not `._`: macOS hides those from the program that
// asks.
const TrialPrefix = ".filex-trial-"

// Is reports whether a file of that name is one the system writes for itself.
func Is(name string) bool {
	base := path.Base(name)
	return base == ".DS_Store" || strings.HasPrefix(base, "._") || strings.HasPrefix(base, TrialPrefix) ||
		strings.EqualFold(base, "Thumbs.db") || strings.EqualFold(base, "desktop.ini")
}

// Store is the files of one drive, by path. Its lock is a leaf.
type Store struct {
	now func() time.Time

	mu    sync.Mutex
	files map[string]*data
	total int64
}

type data struct {
	b     []byte
	mtime time.Time
}

// New is an empty store; now is the clock, nil the real one.
func New(now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{now: now, files: map[string]*data{}}
}

func clean(p string) string { return path.Clean("/" + p) }

// Info is a file here, as fs.FileInfo.
type Info struct {
	name  string
	size  int64
	mtime time.Time
}

func (i Info) Name() string       { return i.name }
func (i Info) Size() int64        { return i.size }
func (i Info) Mode() fs.FileMode  { return 0o644 }
func (i Info) ModTime() time.Time { return i.mtime }
func (i Info) IsDir() bool        { return false }
func (i Info) Sys() any           { return nil }

// Stat answers the file at p, if there is one.
func (s *Store) Stat(p string) (Info, bool) {
	p = clean(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.files[p]
	if d == nil {
		return Info{}, false
	}
	return Info{path.Base(p), int64(len(d.b)), d.mtime}, true
}

// In is the files in the folder dir, by name.
func (s *Store) In(dir string) []Info {
	dir = clean(dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Info
	for p, d := range s.files {
		if path.Dir(p) == dir {
			out = append(out, Info{path.Base(p), int64(len(d.b)), d.mtime})
		}
	}
	slices.SortFunc(out, func(a, b Info) int { return strings.Compare(a.name, b.name) })
	return out
}

// Open opens the file at p to read, or nil when there is none.
func (s *Store) Open(p string) *File {
	p = clean(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.files[p]; d != nil {
		return &File{s: s, d: d, name: path.Base(p)}
	}
	return nil
}

// Create opens the file at p to write, and makes it. empty: what was in it
// goes.
func (s *Store) Create(p string, empty bool) *File {
	p = clean(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.files[p]
	if d == nil || empty {
		s.drop(p)
		d = &data{mtime: s.now()}
		s.files[p] = d
	}
	return &File{s: s, d: d, name: path.Base(p), write: true}
}

// drop forgets the file at p. mu is held.
func (s *Store) drop(p string) {
	if d := s.files[p]; d != nil {
		s.total -= int64(len(d.b))
		delete(s.files, p)
	}
}

// Read is what the file at p holds.
func (s *Store) Read(p string) ([]byte, bool) {
	p = clean(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.files[p]
	if d == nil {
		return nil, false
	}
	return slices.Clone(d.b), true
}

// Remove forgets the file at p, and what is below it if it was a folder. It
// reports whether there was one at p itself.
func (s *Store) Remove(p string) bool {
	p = clean(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	there := s.files[p] != nil
	s.drop(p)
	for k := range s.files {
		if strings.HasPrefix(k, p+"/") {
			s.drop(k)
		}
	}
	return there
}

// Rename moves the file at from, and what is below it if it was a folder. It
// reports whether there was one at from itself.
func (s *Store) Rename(from, to string) bool {
	from, to = clean(from), clean(to)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.files[from]
	if from == to {
		return d != nil
	}
	if d != nil {
		s.drop(to)
		delete(s.files, from)
		s.files[to] = d
	}
	moved := map[string]*data{}
	for k, v := range s.files {
		if rest, below := strings.CutPrefix(k, from+"/"); below {
			delete(s.files, k)
			moved[to+"/"+rest] = v
		}
	}
	for k, v := range moved {
		s.drop(k)
		s.files[k] = v
	}
	return d != nil
}

// File is one open file. It is a webdav.File too.
type File struct {
	s     *Store
	d     *data
	name  string
	write bool
	off   int64
}

func (f *File) Close() error { return nil }

// Same reports whether two open files are one file.
func (f *File) Same(other *File) bool { return other != nil && f.d == other.d }

func (f *File) ReadAt(p []byte, off int64) (int, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if off < 0 {
		return 0, fs.ErrInvalid
	}
	if off >= int64(len(f.d.b)) {
		return 0, io.EOF
	}
	n := copy(p, f.d.b[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *File) Read(p []byte) (int, error) {
	n, err := f.ReadAt(p, f.off)
	f.off += int64(n)
	if n > 0 {
		err = nil
	}
	return n, err
}

func (f *File) WriteAt(p []byte, off int64) (int, error) {
	if !f.write || off < 0 {
		return 0, fs.ErrPermission
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if err := f.fit(max(int64(len(f.d.b)), off+int64(len(p)))); err != nil {
		return 0, err
	}
	f.d.mtime = f.s.now()
	return copy(f.d.b[off:], p), nil
}

// fit makes the file size bytes long. mu is held.
func (f *File) fit(size int64) error {
	had := int64(len(f.d.b))
	if size > fileMax || f.s.total+size-had > allMax {
		return fs.ErrPermission
	}
	if size > had {
		f.d.b = append(f.d.b, make([]byte, size-had)...)
	} else {
		f.d.b = f.d.b[:size]
	}
	f.s.total += size - had
	return nil
}

func (f *File) Write(p []byte) (int, error) {
	n, err := f.WriteAt(p, f.off)
	f.off += int64(n)
	return n, err
}

// Truncate makes the file size bytes long.
func (f *File) Truncate(size int64) error {
	if !f.write || size < 0 {
		return fs.ErrPermission
	}
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	f.d.mtime = f.s.now()
	return f.fit(size)
}

func (f *File) Seek(offset int64, whence int) (int64, error) {
	f.s.mu.Lock()
	size := int64(len(f.d.b))
	f.s.mu.Unlock()
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += f.off
	case io.SeekEnd:
		offset += size
	default:
		return 0, fs.ErrInvalid
	}
	if offset < 0 {
		return 0, fs.ErrInvalid
	}
	f.off = offset
	return offset, nil
}

func (f *File) Readdir(int) ([]fs.FileInfo, error) { return nil, fs.ErrInvalid }

func (f *File) Stat() (fs.FileInfo, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return Info{f.name, int64(len(f.d.b)), f.d.mtime}, nil
}
