// Package sealedspool is a file on this computer's disk that nobody but the
// process that made it can read: the local copy of a file being written, where
// what is written belongs to an end-to-end encrypted folder.
//
// The disk holds AES-CTR under a random key of the file's own, which is in this
// process's memory. A crash, a kill or a stolen disk leaves bytes nobody can
// open - unless the maker of the file put its key (Create) and its Index away
// first, the key encrypted for somebody: that one opens it again (Open).
//
// ⚠ A block that is written again is written under another part of the
// keystream, and a part nobody has written is not on the disk at all. With one
// keystream per offset, two states of the disk (an SSD and a copy-on-write file
// system keep the old one) would give the difference of two versions of the
// text, and a gap filled with zeros would give the keystream itself.
//
// ⚠ It hides, it does not vouch: somebody who can write to the file while the
// process runs can damage what is read back. Who can do that can read the
// process too.
package sealedspool

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync"
)

var (
	// ErrGone is any use of a file after Discard.
	ErrGone = errors.New("the spool file was released")
	// errTorn is a block a failed write left half old and half new.
	errTorn = errors.New("sealedspool: a write to the disk failed here, and what was there is lost")
	errNeg  = errors.New("sealedspool: a negative offset or size")
)

const (
	// blockSize is what is written again as a whole when a byte of it changes.
	blockSize = 4 << 10
	// batch is how many blocks go to the disk at once.
	batch = 256
	torn  = ^uint64(0)
)

// File is one such file. It is safe for concurrent use.
type File struct {
	mu    sync.RWMutex
	f     *os.File
	named bool
	key   cipher.Block
	size  int64
	// blocks says which write each block of the disk is of: its place in the
	// keystream. 0 is a block nobody has written, which reads as zeros. What a
	// block holds after size is zeros too.
	blocks []uint64
	writes uint64
	gone   bool
}

// New makes an empty file in dir ("" is the system's temporary folder).
func New(dir string) (*File, error) {
	f, err := os.CreateTemp(dir, "filex-sealed-*")
	if err != nil {
		return nil, err
	}
	s, key, err := Create(f)
	if err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	clear(key)
	return s, nil
}

// Create is New in the empty file f, which is the File's from then on. The key
// is the caller's to put away or to clear. ⚠ On the disk it may be in no form
// that whoever finds the file can read.
func Create(f *os.File) (*File, []byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	return &File{f: f, named: true, key: block}, key, nil
}

// Index is what of the file has to be known besides its key to read it: how
// long it is, and which write each block is of. It says nothing of the content.
// One taken before a write does not fit the file after it.
func (s *File) Index() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b := binary.BigEndian.AppendUint64(nil, uint64(s.size))
	for _, w := range s.blocks {
		b = binary.BigEndian.AppendUint64(b, w)
	}
	return b
}

// Sync has the system bring to the disk what was written.
func (s *File) Sync() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.gone {
		return ErrGone
	}
	return s.f.Sync()
}

// ErrIndex is an Index that is none.
var ErrIndex = errors.New("sealedspool: this is not the index of a spool file")

// Open reads the file at name again, with the key and the Index its maker put
// away. It can only be read, and Discard leaves it where it is.
func Open(name string, key, index []byte) (*File, error) {
	if len(index) < 8 || len(index)%8 != 0 {
		return nil, ErrIndex
	}
	size := binary.BigEndian.Uint64(index)
	n := uint64(len(index)/8 - 1)
	if size > 1<<62 || n > (size+blockSize-1)/blockSize {
		return nil, ErrIndex
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	s := &File{f: f, key: block, size: int64(size), blocks: make([]uint64, n)}
	for i := range s.blocks {
		s.blocks[i] = binary.BigEndian.Uint64(index[8*(i+1):])
	}
	return s, nil
}

// Unname takes the file's name away where the system lets an open file go on
// without one (not Windows), so that a crash leaves nothing at all.
func (s *File) Unname() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.gone && s.named && os.Remove(s.f.Name()) == nil {
		s.named = false
	}
}

// Size is how long the file is.
func (s *File) Size() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.size
}

// ReadAt is io.ReaderAt.
func (s *File) ReadAt(p []byte, off int64) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.gone {
		return 0, ErrGone
	}
	if off < 0 {
		return 0, errNeg
	}
	if off >= s.size {
		return 0, io.EOF
	}
	want := int(min(int64(len(p)), s.size-off))
	buf := make([]byte, span(off, want))
	for n := 0; n < want; {
		at := off + int64(n)
		part := buf[:span(at, want-n)]
		if err := s.load(part, at/blockSize); err != nil {
			return n, err
		}
		n += copy(p[n:want], part[at%blockSize:])
	}
	if want < len(p) {
		return want, io.EOF
	}
	return want, nil
}

// WriteAt is io.WriterAt. A gap it leaves before off reads as zeros.
func (s *File) WriteAt(p []byte, off int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone {
		return 0, ErrGone
	}
	if off < 0 {
		return 0, errNeg
	}
	buf := make([]byte, span(off, len(p)))
	for n := 0; n < len(p); {
		at := off + int64(n)
		part, skip := buf[:span(at, len(p)-n)], int(at%blockSize)
		first, last := at/blockSize, len(part)-blockSize
		end := min(skip+len(p)-n, len(part))
		// The blocks at the two ends keep what is not written over.
		if skip > 0 || end < blockSize {
			if err := s.load(part[:blockSize], first); err != nil {
				return n, err
			}
		}
		if last > 0 && end < len(part) {
			if err := s.load(part[last:], first+int64(last/blockSize)); err != nil {
				return n, err
			}
		}
		copy(part[skip:end], p[n:])
		done, err := s.store(part, first)
		if done = min(done, end) - skip; done > 0 {
			n += done
			s.size = max(s.size, off+int64(n))
		}
		if err != nil {
			return n, err
		}
	}
	return len(p), nil
}

// Truncate makes the file size bytes long.
func (s *File) Truncate(size int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone {
		return ErrGone
	}
	if size < 0 {
		return errNeg
	}
	if size >= s.size {
		s.size = size
		return nil
	}
	if cut, b := size%blockSize, size/blockSize; cut > 0 && s.written(b) != 0 {
		buf := make([]byte, blockSize)
		if err := s.load(buf, b); err != nil {
			return err
		}
		clear(buf[cut:])
		if _, err := s.store(buf, b); err != nil {
			return err
		}
	}
	s.size = size
	if n := (size + blockSize - 1) / blockSize; n < int64(len(s.blocks)) {
		s.blocks = s.blocks[:n]
		return s.f.Truncate(n * blockSize)
	}
	return nil
}

// Discard deletes the file and forgets its key. Once is enough.
func (s *File) Discard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone {
		return
	}
	s.gone, s.key, s.blocks = true, nil, nil
	_ = s.f.Close()
	if s.named {
		_ = os.Remove(s.f.Name())
	}
}

// span is how many bytes the blocks have that n bytes from off lie in, one
// batch at most.
func span(off int64, n int) int {
	return min((int(off%blockSize)+n+blockSize-1)/blockSize, batch) * blockSize
}

func (s *File) written(block int64) uint64 {
	if block < int64(len(s.blocks)) {
		return s.blocks[block]
	}
	return 0
}

// load reads the blocks from first into buf.
func (s *File) load(buf []byte, first int64) error {
	n, rerr := s.f.ReadAt(buf, first*blockSize)
	for at := 0; at < len(buf); at += blockSize {
		b := buf[at : at+blockSize]
		switch write := s.written(first + int64(at/blockSize)); {
		case write == 0:
			clear(b)
		case write == torn:
			return errTorn
		case n < at+blockSize:
			if rerr == nil || errors.Is(rerr, io.EOF) {
				rerr = io.ErrUnexpectedEOF // somebody has cut the file
			}
			return rerr
		default:
			s.xor(b, write)
		}
	}
	return nil
}

// store seals buf in place and writes it as the blocks from first. It answers
// how many bytes are written.
func (s *File) store(buf []byte, first int64) (int, error) {
	from := s.writes
	for at := 0; at < len(buf); at += blockSize {
		s.writes++
		s.xor(buf[at:at+blockSize], s.writes)
	}
	n, err := s.f.WriteAt(buf, first*blockSize)
	for i := 0; i*blockSize < n; i++ {
		b := first + int64(i)
		for int64(len(s.blocks)) <= b {
			s.blocks = append(s.blocks, 0)
		}
		if (i+1)*blockSize <= n {
			s.blocks[b] = from + uint64(i) + 1
		} else if s.blocks[b] != 0 {
			s.blocks[b] = torn
		}
	}
	return n, err
}

func (s *File) xor(b []byte, write uint64) {
	var iv [aes.BlockSize]byte
	binary.BigEndian.PutUint64(iv[:], write)
	cipher.NewCTR(s.key, iv[:]).XORKeyStream(b, b)
}
