package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
)

// RangeSource is the ranged-read shape the seeker needs, already bound to
// one file. *filebody.Source implements it for BOTH backings — the storage
// driver and filex's staging area — which is why a file that is still
// being transferred seeks and resumes exactly like a stored one. BoundRange
// binds a RangeReader driver to one path (an app's stream session reads its
// file that way, internal/wasmplugin mediasource.go).
type RangeSource interface {
	ReadRange(ctx context.Context, off, length int64) (io.ReadCloser, error)
}

// BoundRange is a RangeReader bound to one path: a RangeSource.
type BoundRange struct {
	Reader RangeReader
	Path   string
}

// ReadRange reads [off, off+length) of the bound path.
func (b BoundRange) ReadRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	return b.Reader.ReadRange(ctx, b.Path, off, length)
}

// RangeSeeker is a lazy io.ReadSeeker over a RangeSource, so a file
// body can be served through http.ServeContent (206, Content-Range,
// If-Range, 416) without the backend ever sending a byte the client did
// not ask for.
//
// ⚠ The whole point is that Seek is free. http.ServeContent measures the
// body by seeking to the end and back before it serves anything; a seeker
// that opened a stream to answer that would fetch the entire object on
// every request — slower than the io.Copy path it replaces. So Seek only
// moves a counter, and a stream is opened on the first Read that follows,
// starting AT the requested offset. Nothing is ever re-read from 0 to
// reach a seek target.
type RangeSeeker struct {
	ctx  context.Context
	src  RangeSource
	size int64

	rc   io.ReadCloser
	pos  int64 // logical read position (what Seek moves)
	rpos int64 // position of rc's next byte; rc is stale when pos != rpos
}

// NewRangeSeeker builds a seeker positioned at the start of the object.
func NewRangeSeeker(ctx context.Context, src RangeSource, size int64) *RangeSeeker {
	return &RangeSeeker{ctx: ctx, src: src, size: size}
}

// Adopt takes ownership of an already-open stream that starts at byte 0.
// The download path uses it so a request without a Range header opens
// exactly one stream, at the same moment it did before this existed —
// which is also what lets a backend read error still answer 500 instead of
// a truncated 200.
func (s *RangeSeeker) Adopt(rc io.ReadCloser) {
	s.rc, s.pos, s.rpos = rc, 0, 0
}

func (s *RangeSeeker) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = s.pos + offset
	case io.SeekEnd:
		abs = s.size + offset
	default:
		return 0, fs.ErrInvalid
	}
	if abs < 0 {
		return 0, fs.ErrInvalid
	}
	s.pos = abs
	return abs, nil
}

func (s *RangeSeeker) Read(p []byte) (int, error) {
	if s.pos >= s.size {
		// Past the end we know about: answer EOF rather than asking the
		// backend for a window it would have to refuse.
		return 0, io.EOF
	}
	if s.rc == nil || s.pos != s.rpos {
		if err := s.open(); err != nil {
			return 0, err
		}
	}
	n, err := s.rc.Read(p)
	s.pos += int64(n)
	s.rpos += int64(n)
	return n, err
}

// open drops any stale stream and starts a new one at the current
// position, running to the end of the object — http.ServeContent stops
// copying at the range length itself, and Close then aborts the rest.
func (s *RangeSeeker) open() error {
	s.closeStream()
	rc, err := s.src.ReadRange(s.ctx, s.pos, -1)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return fs.ErrNotExist
		}
		return err
	}
	s.rc = rc
	s.rpos = s.pos
	return nil
}

func (s *RangeSeeker) closeStream() {
	if s.rc != nil {
		_ = s.rc.Close()
		s.rc = nil
	}
}

// Close releases the backend stream. Safe to call more than once.
func (s *RangeSeeker) Close() error {
	s.closeStream()
	return nil
}
