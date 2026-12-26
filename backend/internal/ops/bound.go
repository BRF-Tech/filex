package ops

import (
	"fmt"
	"io"
)

// roomStep is how much further a file of unknown size is let grow at a time.
const roomStep = 8 << 20

// boundSource holds a source to what was said of it before it was read. One
// that declared a size gives no more than that: the size is what the quota was
// asked for, and what the copy is verified against at the end. One that did
// not (a WebDAV server that sends no getcontentlength) asks room for each
// further stretch before those bytes go on. room nil: nothing to ask.
//
// ⚠ A Seeker stays one: a driver that rewinds the body for a retry looks for it.
func boundSource(rc io.ReadCloser, size int64, room func(more int64) error) io.ReadCloser {
	if size <= 0 && room == nil {
		return rc
	}
	b := &boundReader{ReadCloser: rc, size: size, room: room, step: roomStep}
	if sk, ok := rc.(io.Seeker); ok {
		return &seekableBoundReader{boundReader: b, seeker: sk}
	}
	return b
}

type boundReader struct {
	io.ReadCloser
	size    int64
	room    func(more int64) error
	pos     int64
	granted int64
	step    int64
	failed  error
}

func (b *boundReader) Read(p []byte) (int, error) {
	if b.failed != nil {
		return 0, b.failed
	}
	n, err := b.ReadCloser.Read(p)
	b.pos += int64(n)
	switch {
	case b.size > 0 && b.pos > b.size:
		b.failed = fmt.Errorf("the source sends more than the %d bytes it declared", b.size)
	case b.size <= 0 && b.room != nil && b.pos > b.granted:
		// In steps, smaller ones when a whole one is more than is left.
		more := b.pos - b.granted
		for b.step > more {
			if b.room(b.step) == nil {
				b.granted += b.step
				return n, err
			}
			b.step /= 2
		}
		if b.failed = b.room(more); b.failed == nil {
			b.granted += more
		}
	}
	if b.failed != nil {
		return 0, b.failed
	}
	return n, err
}

type seekableBoundReader struct {
	*boundReader
	seeker io.Seeker
}

func (b *seekableBoundReader) Seek(offset int64, whence int) (int64, error) {
	at, err := b.seeker.Seek(offset, whence)
	if err == nil {
		b.pos = at
	}
	return at, err
}
