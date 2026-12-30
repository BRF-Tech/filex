// Package filesum is the one door a file's bytes go through on their way to a
// storage: the SHA-256 is computed from the bytes while the driver takes them,
// so no write reads its file a second time, and it is handed to the row that
// records the file (db.WithWrittenDigest).
//
// ⚠⚠ A write surface calls Write or WriteWithMime here, never the driver's own
// Write, and does the file's bookkeeping on the context it gets back. A
// surface that goes past this door still stores the file, and its row says
// "no checksum". TestWritesGoThroughFilesum keeps the list of exceptions.
//
// The digest is of the bytes that reach the storage. For a file inside an
// encrypted folder those are the ciphertext, sealed on the person's own
// device: the digest says nothing about the plain content, and none of the
// plain content is ever sent here to be hashed.
package filesum

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Reader hashes a body while it is read, once: a body a driver rewinds (an S3
// signer reads a part, rewinds, and sends it) is not hashed twice.
//
// It is used from one goroutine, as the body it wraps is.
type Reader struct {
	r io.Reader
	h hash.Hash
	// pos is where the next read starts, hashed how much of the body is in h.
	pos, hashed int64
	// gap: bytes past hashed were read without those before them (a seek
	// forward). There is no digest then.
	gap bool
	eof bool
}

// seekReader is Reader over a body that can rewind. The two are told apart by
// type: a driver decides how it sends a body by whether it is an io.Seeker.
type seekReader struct {
	*Reader
	s    io.Seeker
	base int64
}

// NewReader wraps body. The reader it returns is an io.Seeker exactly when
// body is one; the Reader answers the digest once the body was read.
func NewReader(body io.Reader) (io.Reader, *Reader) {
	r := &Reader{r: body, h: sha256.New()}
	if s, ok := body.(io.Seeker); ok {
		if at, err := s.Seek(0, io.SeekCurrent); err == nil {
			return &seekReader{Reader: r, s: s, base: at}, r
		}
	}
	return r, r
}

func (r *Reader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		switch end := r.pos + int64(n); {
		case r.pos > r.hashed:
			r.gap = true
		case end > r.hashed:
			_, _ = r.h.Write(p[r.hashed-r.pos : n])
			r.hashed = end
		}
		r.pos += int64(n)
	}
	if err == io.EOF {
		r.eof = true
	}
	return n, err
}

func (r *seekReader) Seek(offset int64, whence int) (int64, error) {
	at, err := r.s.Seek(offset, whence)
	if err == nil {
		r.pos = at - r.base
	}
	return at, err
}

// Sum is the SHA-256 of the body, in hex, and how many bytes it covers. ""
// when it does not cover the whole body: size bytes, or everything up to the
// end when size is negative (not known).
func (r *Reader) Sum(size int64) (string, int64) {
	if r.gap || size >= 0 && r.hashed != size || size < 0 && !r.eof {
		return "", r.hashed
	}
	return hex.EncodeToString(r.h.Sum(nil)), r.hashed
}

// Write writes body, size bytes, to rel on w. The context it returns carries
// the file's digest to its row: every catalogue write of THIS file is made on
// it, and none of another file's.
func Write(ctx context.Context, w storage.Writer, rel string, body io.Reader, size int64) (context.Context, error) {
	sum, n, err := put(body, size, func(body io.Reader) error {
		return w.Write(ctx, rel, body, size)
	})
	if err != nil {
		return ctx, err
	}
	return db.WithWrittenDigest(ctx, rel, n, sum), nil
}

// WriteWithMime is Write for a storage that keeps the content type
// (storage.WriteWithMime).
func WriteWithMime(ctx context.Context, w storage.Writer, rel string, body io.Reader, size int64, mime string) (context.Context, error) {
	sum, n, err := put(body, size, func(body io.Reader) error {
		return storage.WriteWithMime(ctx, w, rel, body, size, mime)
	})
	if err != nil {
		return ctx, err
	}
	return db.WithWrittenDigest(ctx, rel, n, sum), nil
}

// put runs write with a body that is hashed as it is read, unless it was
// hashed already (Checked).
func put(body io.Reader, size int64, write func(io.Reader) error) (string, int64, error) {
	if c, ok := body.(*checkedBody); ok && c.size == size {
		// The driver gets the body itself, not the wrapper: nothing between it
		// and the bytes is needed any more.
		return c.sum, c.size, write(c.ReadSeeker)
	}
	hashing, r := NewReader(body)
	if err := write(hashing); err != nil {
		return "", 0, err
	}
	sum, n := r.Sum(size)
	return sum, n, nil
}

// Of is the SHA-256 of b, in hex.
func Of(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
