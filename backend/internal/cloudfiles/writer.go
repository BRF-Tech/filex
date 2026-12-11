package cloudfiles

import (
	"errors"
	"fmt"
)

// Alignment is the platform's transfer granularity: every TRANSFER_DATA
// starts on a multiple of it, and every one but the one that ends at the end
// of the file is a multiple of it long.
const Alignment = 4096

// DefaultBlock is how much DataWriter gathers before one transfer: the
// `filex mount` block size, a multiple of Alignment.
const DefaultBlock = 4 << 20

// clampRange turns a FETCH_DATA request into the range to transfer: a
// negative length (CF_EOF) or one past the end of the file means "to the
// end of the file". The offset must be aligned and inside the file.
func clampRange(offset, length, fileSize int64) (int64, int64, error) {
	if fileSize < 0 {
		return 0, 0, fmt.Errorf("cloudfiles: negative file size %d", fileSize)
	}
	if offset < 0 || offset > fileSize {
		return 0, 0, fmt.Errorf("cloudfiles: offset %d outside a file of %d bytes", offset, fileSize)
	}
	if offset%Alignment != 0 {
		return 0, 0, fmt.Errorf("cloudfiles: offset %d is not a multiple of %d", offset, Alignment)
	}
	if length < 0 || length > fileSize-offset {
		length = fileSize - offset
	}
	return offset, length, nil
}

// DataWriter hands a FETCH_DATA request's bytes to Windows. The provider
// writes the requested range in order; the writer gathers it into blocks
// that keep to the platform's alignment rules and transfers each one, which
// also resets the platform's 60-second timer.
type DataWriter struct {
	next     int64 // offset of buf[0]
	end      int64 // end of the requested range
	fileSize int64
	block    int
	buf      []byte
	transfer func(offset int64, b []byte) error
	err      error
	closed   bool
}

// NewDataWriter is the writer for [offset, offset+length) of a file of
// fileSize bytes; transfer is called with each block in order. The
// connection makes one per FETCH_DATA; a provider's tests make their own.
func NewDataWriter(offset, length, fileSize int64, block int, transfer func(int64, []byte) error) (*DataWriter, error) {
	return newDataWriter(offset, length, fileSize, block, transfer)
}

func newDataWriter(offset, length, fileSize int64, block int, transfer func(int64, []byte) error) (*DataWriter, error) {
	offset, length, err := clampRange(offset, length, fileSize)
	if err != nil {
		return nil, err
	}
	if block <= 0 {
		block = DefaultBlock
	}
	if block%Alignment != 0 {
		return nil, fmt.Errorf("cloudfiles: block %d is not a multiple of %d", block, Alignment)
	}
	return &DataWriter{next: offset, end: offset + length, fileSize: fileSize, block: block, transfer: transfer}, nil
}

// Offset is where the next byte written goes in the file.
func (w *DataWriter) Offset() int64 { return w.next + int64(len(w.buf)) }

// Remaining is how many bytes of the request are still to be written.
func (w *DataWriter) Remaining() int64 { return w.end - w.Offset() }

// ErrTooMuch is returned when the provider writes past the requested range.
var ErrTooMuch = errors.New("cloudfiles: more bytes than the request asked for")

// ErrShort is returned by Close when the provider wrote less than the
// requested range (the server file got shorter, for one).
var ErrShort = errors.New("cloudfiles: fewer bytes than the request asked for")

func (w *DataWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if w.closed {
		return 0, errClosedWriter
	}
	n := 0
	if int64(len(p)) > w.Remaining() {
		p = p[:w.Remaining()]
		w.err = ErrTooMuch
	}
	for len(p) > 0 {
		room := w.block - len(w.buf)
		take := len(p)
		if take > room {
			take = room
		}
		w.buf = append(w.buf, p[:take]...)
		p = p[take:]
		n += take
		if len(w.buf) == w.block {
			if err := w.flush(); err != nil {
				w.err = err
				return n, err
			}
		}
	}
	if w.err != nil {
		return n, w.err
	}
	return n, nil
}

func (w *DataWriter) flush() error {
	if len(w.buf) == 0 {
		return nil
	}
	end := w.next + int64(len(w.buf))
	if end != w.fileSize && len(w.buf)%Alignment != 0 {
		return fmt.Errorf("cloudfiles: unaligned transfer of %d bytes at %d before the end of the file", len(w.buf), w.next)
	}
	if err := w.transfer(w.next, w.buf); err != nil {
		return err
	}
	w.next = end
	w.buf = w.buf[:0]
	return nil
}

var errClosedWriter = errors.New("cloudfiles: write after close")

// Close transfers what is gathered. It is an error to stop short of the
// requested range; the caller then fails the rest of the request.
func (w *DataWriter) Close() error {
	if w.closed {
		return w.err
	}
	w.closed = true
	if w.err != nil {
		return w.err
	}
	if w.Offset() != w.end {
		w.err = fmt.Errorf("%w: %d of %d", ErrShort, w.Offset(), w.end)
		return w.err
	}
	// The last block may be unaligned only when it ends the file; a request
	// that ends inside the file always ends on an alignment boundary (the
	// platform asks for aligned ranges), so flush's check is a guard.
	if err := w.flush(); err != nil {
		w.err = err
		return err
	}
	return nil
}

// failFrom is where a failed request's remainder starts: everything before
// it has been transferred; it is always aligned.
func (w *DataWriter) failFrom() int64 { return w.next }

// failEnd is the end of the request.
func (w *DataWriter) failEnd() int64 { return w.end }
