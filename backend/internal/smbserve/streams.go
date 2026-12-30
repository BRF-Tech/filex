package smbserve

import (
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// Named streams: data beside a file under a name of its own, written as
// file:name in a path. macOS stores Finder tags and resource forks this way,
// and writes a ._ file next to every file on a drive that has none; Windows
// notes where a download came from.
//
// ⚠ They are kept in memory for as long as the file is open, and are gone when
// its last handle closes. filex has nowhere to put them, and a client that is
// refused one gives up on the whole copy.
//
// Inside the server a stream is its file's path, streamSeparator and the
// stream's name. The separator is a NUL, which no name can hold.
const streamSeparator = "\x00"

const (
	maxStream      = 1 << 20  // Bytes in one
	maxStreamBytes = 32 << 20 // In all of them
	maxStreamsOf   = 32       // Of one file
)

func streamPath(base, stream string) string { return base + streamSeparator + stream }

// splitStreamPath is the inverse of streamPath. ok is false for a path
// without a stream.
func splitStreamPath(p string) (base, stream string, ok bool) {
	return strings.Cut(p, streamSeparator)
}

func isStreamPath(p string) bool { return strings.Contains(p, streamSeparator) }

// streams holds the named streams of every open file.
type streams struct {
	mu    sync.Mutex
	files map[string]*streamedFile
	bytes int
}

type streamedFile struct {
	refs  int
	named map[string]*streamData
}

type streamData struct {
	all  *streams
	name string
	data []byte
	mod  time.Time
	gone bool
}

// retain notes an open of a file or of one of its streams.
func (s *streams) retain(base string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]*streamedFile{}
	}
	f := s.files[base]
	if f == nil {
		f = &streamedFile{named: map[string]*streamData{}}
		s.files[base] = f
	}
	f.refs++
}

func (s *streams) released(base string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[base]
	if f == nil {
		return
	}
	if f.refs--; f.refs > 0 {
		return
	}
	for _, d := range f.named {
		s.dropLocked(d)
	}
	delete(s.files, base)
}

func (s *streams) dropLocked(d *streamData) {
	if !d.gone {
		d.gone = true
		s.bytes -= len(d.data)
		d.data = nil
	}
}

func (s *streams) find(base, stream string) *streamData {
	if f := s.files[base]; f != nil {
		return f.named[localname.Lower(stream)]
	}
	return nil
}

func (s *streams) stat(base, stream string) (FileInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(base, stream)
	if d == nil {
		return FileInfo{}, os.ErrNotExist
	}
	return d.infoLocked(), nil
}

func (s *streams) open(base, stream string, create, truncate bool) (File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.find(base, stream)
	if d == nil {
		f := s.files[base]
		if !create || f == nil {
			return nil, os.ErrNotExist
		}
		if len(f.named) >= maxStreamsOf {
			return nil, ErrNoSpace
		}
		d = &streamData{all: s, name: stream, mod: time.Now()}
		f.named[localname.Lower(stream)] = d
	} else if truncate {
		_ = d.resizeLocked(0)
	}
	return d, nil
}

func (s *streams) remove(base, stream string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.find(base, stream); d != nil {
		s.dropLocked(d)
		delete(s.files[base].named, localname.Lower(stream))
	}
}

// renamed moves the streams of a file with it.
func (s *streams) renamed(from, to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[from]
	if f == nil || from == to {
		return
	}
	delete(s.files, from)
	s.files[to] = f
}

// list names the streams of a file.
func (s *streams) list(base string) []FileInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []FileInfo{}
	if f := s.files[base]; f != nil {
		for _, d := range f.named {
			out = append(out, d.infoLocked())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (d *streamData) infoLocked() FileInfo {
	return FileInfo{Name: d.name, Size: int64(len(d.data)), ModTime: d.mod}
}

func (d *streamData) resizeLocked(size int) error {
	if d.gone {
		return os.ErrNotExist
	}
	if size > maxStream {
		return ErrTooLarge
	}
	if grow := size - len(d.data); d.all.bytes+grow > maxStreamBytes {
		return ErrNoSpace
	}
	d.all.bytes += size - len(d.data)
	if size <= len(d.data) {
		clear(d.data[size:])
		d.data = d.data[:size]
	} else {
		d.data = append(d.data, make([]byte, size-len(d.data))...)
	}
	d.mod = time.Now()
	return nil
}

func (d *streamData) ReadAt(b []byte, off int64) (int, error) {
	d.all.mu.Lock()
	defer d.all.mu.Unlock()
	if off < 0 || off >= int64(len(d.data)) {
		return 0, io.EOF
	}
	n := copy(b, d.data[off:])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func (d *streamData) WriteAt(b []byte, off int64) (int, error) {
	d.all.mu.Lock()
	defer d.all.mu.Unlock()
	if off < 0 || off > maxStream {
		return 0, ErrTooLarge
	}
	if end := int(off) + len(b); end > len(d.data) {
		if err := d.resizeLocked(end); err != nil {
			return 0, err
		}
	}
	d.mod = time.Now()
	return copy(d.data[off:], b), nil
}

func (d *streamData) Truncate(size int64) error {
	if size < 0 || size > maxStream {
		return ErrTooLarge
	}
	d.all.mu.Lock()
	defer d.all.mu.Unlock()
	return d.resizeLocked(int(size))
}

func (d *streamData) Sync() error  { return nil }
func (d *streamData) Close() error { return nil }

func (d *streamData) Stat() FileInfo {
	d.all.mu.Lock()
	defer d.all.mu.Unlock()
	return d.infoLocked()
}

// streamInfo is FILE_STREAM_INFORMATION: the file's own data first, then
// every named stream, each entry on 8 bytes.
func (s *Served) streamInfo(base string, info FileInfo) []byte {
	type entry struct {
		name string
		size int64
	}
	entries := []entry{}
	if !info.IsDir {
		entries = append(entries, entry{"::$DATA", info.Size})
	}
	for _, d := range s.streams.list(base) {
		entries = append(entries, entry{":" + toWireName(d.Name) + ":$DATA", d.Size})
	}
	w := wire.NewWriter(64 * len(entries))
	for i, e := range entries {
		start := w.Len()
		name := wire.EncodeUTF16(e.name)
		w.U32(0)
		w.U32(uint32(len(name)))
		w.U64(uint64(e.size))
		w.U64(allocationOf(e.size))
		w.Bytes(name)
		if i < len(entries)-1 {
			w.Align(8)
			w.PutU32(start, uint32(w.Len()-start))
		}
	}
	return w.B
}
