package e2e

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// What the server can say of a whole encrypted file without its key: that the
// header is one, that the file is as long as its format or its header says, and
// that the body looks like ciphertext. ⚠ It cannot say that the body opens:
// some bytes put after a 0x01 file that look random, or are too few to look
// like anything, are not seen here (SealHead sees them when the file replaces
// one with the same header).

const (
	sealedHeaderLen = 97 // folder file, 0x01 and 0x02
	sealedTagLen    = 16
	sealedLog2Off   = 76
)

// ErrNotSealed: the bytes are not an encrypted file, or not one whole and
// nothing else.
var ErrNotSealed = errors.New("not a whole encrypted file")

func notSealed(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrNotSealed, fmt.Sprintf(format, a...))
}

// sealedForm is what a header says of the file it starts.
type sealedForm struct {
	header int64 // its length
	// fits reports whether a whole file can be size bytes long; at most is the
	// longest it can be, -1 for no limit.
	fits   func(size int64) bool
	atMost int64
}

// readSealedForm reads the header at the start of head. need is how many bytes
// of the file it takes to know when head is too short for it.
func readSealedForm(head []byte) (f sealedForm, need int, err error) {
	if len(head) < len(MagicPrefix)+1 {
		return f, len(MagicPrefix) + 1, notSealed("no header")
	}
	version := head[len(MagicPrefix)]
	switch {
	case HasMagicPrefix(head):
		if len(head) < sealedHeaderLen {
			return f, sealedHeaderLen, notSealed("the header is cut short")
		}
		f = sealedForm{header: sealedHeaderLen, atMost: -1, fits: func(n int64) bool { return n >= sealedHeaderLen+sealedTagLen }}
		switch version {
		case 1:
			if !allZero(head[81:sealedHeaderLen]) {
				return f, 0, notSealed("the header's reserved bytes are not zero")
			}
		case 2:
			log2 := head[sealedLog2Off]
			if log2 < 10 || log2 > 24 {
				return f, 0, notSealed("chunks of 2^%d", log2)
			}
			if !allZero(head[77:sealedHeaderLen]) {
				return f, 0, notSealed("the header's reserved bytes are not zero")
			}
			f.fits = func(n int64) bool {
				body, chunk := n-sealedHeaderLen, int64(1)<<log2+sealedTagLen
				last := body % chunk
				return body == sealedTagLen || body > sealedTagLen && (last == 0 || last > sealedTagLen)
			}
		}
		// A version of a filex to come: its body is looked at, not its form.
		return f, 0, nil
	case bytes.HasPrefix(head, FileMagicPrefix):
		if len(head) < FileHeaderFixedLen {
			return f, FileHeaderFixedLen, notSealed("the header is cut short")
		}
		n := binary.BigEndian.Uint32(head[9:FileHeaderFixedLen])
		if n == 0 || n > FileHeaderMaxLen {
			return f, 0, notSealed("a header of %d bytes", n)
		}
		if all := FileHeaderFixedLen + int(n); len(head) < all {
			return f, all, notSealed("the header is cut short")
		}
		h, ok := ReadFileHeader(head)
		if !ok {
			return f, 0, notSealed("the header is not one")
		}
		size, log2 := int64(-1), int64(0)
		_ = json.Unmarshal(h["size"], &size)
		_ = json.Unmarshal(h["chunk"], &log2)
		if size < 0 || log2 < 10 || log2 > 24 {
			return f, 0, notSealed("the header does not say how long the content is")
		}
		f.header = FileHeaderFixedLen + int64(n)
		f.atMost = f.header + size + sealedTagLen*max(1, (size+(1<<log2)-1)>>log2)
	case HasVaultMagic(head):
		if len(head) < 11 {
			return f, 11, notSealed("the header is cut short")
		}
		switch {
		case head[9] == VaultKindPack && head[10] >= 10 && head[10] <= 30:
			f.header, f.atMost = VaultPackHeaderLen, int64(1)<<head[10]
		case head[9] == VaultKindIndex:
			return sealedForm{header: VaultIndexHeaderLen, atMost: VaultIndexReadMax, fits: ValidVaultIndexSize}, 0, nil
		default:
			return f, 0, notSealed("neither a pack nor an index file")
		}
	default:
		return f, 0, notSealed("no header")
	}
	whole := f.atMost
	f.fits = func(n int64) bool { return n == whole }
	return f, 0, nil
}

// maxSealHead holds every header there is.
const maxSealHead = FileHeaderFixedLen + FileHeaderMaxLen

// SealHead reads the header r starts with, the part that changes whenever a
// file is encrypted (a new key or nonce each time): two files with one header
// and other contents are not both encrypted files. ErrNotSealed for no header.
func SealHead(r io.Reader) ([]byte, error) {
	b, _, err := readSealHead(r)
	return b, err
}

func readSealHead(r io.Reader) ([]byte, sealedForm, error) {
	head := make([]byte, 0, 128)
	for need := len(MagicPrefix) + 1; ; {
		at := len(head)
		head = append(head, make([]byte, need-at)...)
		n, err := io.ReadFull(r, head[at:])
		head = head[:at+n]
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, sealedForm{}, err
		}
		short := err != nil
		f, more, err := readSealedForm(head)
		if err == nil && int64(len(head)) < f.header {
			more, err = int(f.header), notSealed("the header is cut short")
		}
		if err == nil || more <= len(head) || more > maxSealHead || short {
			return head, f, err
		}
		need = more
	}
}

// CheckSealed reads r to its end and answers ErrNotSealed when it is not one
// whole encrypted file, or r's own error.
func CheckSealed(r io.Reader) error {
	head, form, err := readSealHead(r)
	if err != nil {
		return err
	}
	size := int64(len(head))
	var look bodyLook
	look.add(head[form.header:])
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		size += int64(n)
		look.add(buf[:n])
		if look.plain {
			return notSealed("a part of it is readable")
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if look.end() {
		return notSealed("a part of it is readable")
	}
	if form.fits != nil && !form.fits(size) {
		return notSealed("%d bytes are more or less than its header says", size)
	}
	return nil
}

// CheckSealedPart is CheckSealed for a file whose parts are still coming, of
// which size bytes are there and [from, to) is to be looked at. r starts with the
// header, or with as much of it as came.
func CheckSealedPart(r io.ReaderAt, size, from, to int64) error {
	_, form, err := readSealHead(io.NewSectionReader(r, 0, size))
	if errors.Is(err, ErrNotSealed) && size < maxSealHead {
		if cut := cutHeader(r, size); cut {
			return nil // the rest of the header is to come
		}
	}
	if err != nil {
		return err
	}
	if form.atMost >= 0 && size > form.atMost {
		return notSealed("%d bytes are more than its header says", size)
	}
	from = max(form.header, from)
	if from >= to {
		return nil
	}
	b := make([]byte, 64<<10)
	var look bodyLook
	for at := from; at < to; {
		n, err := r.ReadAt(b[:min(int64(len(b)), to-at)], at)
		look.add(b[:n])
		at += int64(n)
		if n == 0 && err != nil {
			return err
		}
	}
	if look.end() {
		return notSealed("a part of it is readable")
	}
	return nil
}

// cutHeader reports whether what there is can be the start of a header.
func cutHeader(r io.ReaderAt, size int64) bool {
	head := make([]byte, size)
	if _, err := r.ReadAt(head, 0); err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	_, need, err := readSealedForm(head)
	return err != nil && int64(need) > size && HasEncryptedPrefix(head)
}

const (
	lookWindow = 1024
	// minLook is the fewest bytes a count says something of.
	minLook = 64
	// uneven is a chi-squared of the byte counts of a window that ciphertext
	// (255, give or take 23) does not reach in as many files as there are.
	uneven = 700
	// textEnough is the evidence for text, in nats: ciphertext reaches it once
	// in some 10^21 bytes, a text within about 60 bytes, one full of letters
	// beyond ASCII within some 100.
	textEnough    = 50.0
	textPrintable = 0.83
	textOther     = -1.64
)

// bodyLook looks for a part that is not ciphertext: text, or bytes that are
// not evenly spread (zeros, a program, a picture without compression). What is
// compressed is as even as ciphertext, and passes.
type bodyLook struct {
	count [256]int32
	n     int
	last  [lookWindow]byte // the last bytes seen, a ring
	seen  int64
	text  float64
	plain bool
}

func (l *bodyLook) add(b []byte) {
	for _, c := range b {
		if c >= 0x20 && c < 0x7f || c >= '\t' && c <= '\r' {
			if l.text += textPrintable; l.text >= textEnough {
				l.plain = true
			}
		} else if l.text += textOther; l.text < 0 {
			l.text = 0
		}
		l.last[l.seen%lookWindow] = c
		l.seen++
		l.count[c]++
		if l.n++; l.n == lookWindow {
			l.window()
		}
	}
}

func (l *bodyLook) window() {
	want := float64(l.n) / 256
	sum := 0.0
	for i, c := range l.count {
		d := float64(c) - want
		sum += d * d
		l.count[i] = 0
	}
	if l.n >= minLook && sum/want > uneven {
		l.plain = true
	}
	l.n = 0
}

// end looks at the last bytes, which may have come short of a window, and
// answers for all of them.
func (l *bodyLook) end() bool {
	if l.n > 0 && l.seen > lookWindow {
		l.count, l.n = [256]int32{}, lookWindow
		for _, c := range l.last {
			l.count[c]++
		}
	}
	if l.n > 0 {
		l.window()
	}
	return l.plain
}
