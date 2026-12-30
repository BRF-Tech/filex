package e2edecrypt

import (
	"crypto/cipher"
	"errors"
	"fmt"
)

// Reading a folder file from the middle: what a drive needs (internal/e2eview)
// and `filex decrypt`, which goes from the first byte to the last, does not.
// The format is the same; the rules are DecryptFileStream's.

// HeaderLen is the length of a folder file's header, both versions.
const HeaderLen = headerLen

var (
	// ErrNotEncrypted: the file does not start as an encrypted file does. It
	// lies in the encrypted folder as it is, readable.
	ErrNotEncrypted = errors.New("the file is not encrypted")
	// ErrTruncated: the file provably ends before its content does. ⚠ Not every
	// cut can be told from damage: a 0x01 file has one tag at its end and
	// nowhere says how long it is, so a cut one is ErrContent alone.
	ErrTruncated = errStreamTruncated
	// ErrFileKey: the file's key does not open with this folder's key: its
	// header is damaged, or it was written under another folder key.
	ErrFileKey = fmt.Errorf("the file key does not unwrap: %w", ErrContent)
)

// PlainSizeOf is the inverse of EncryptedFileSize: how long the content is of
// an encrypted file of stored bytes, going by the format a writer picks for
// that length. false for a length no writer makes. A file's own header says it
// for certain (FileHead.PlainSize).
func PlainSizeOf(stored int64) (int64, bool) {
	if n := stored - headerLen - gcmTagLen; n <= MaxOneShot {
		return max(n, 0), n >= 0
	}
	n, err := streamPlainSize(stored-headerLen, StreamChunkLog2)
	return n, err == nil && n > MaxOneShot
}

func streamPlainSize(body int64, log2 int) (int64, error) {
	full := int64(1)<<log2 + gcmTagLen
	chunks := (body + full - 1) / full
	last := body - (chunks-1)*full
	switch {
	case body <= 0 || last < gcmTagLen:
		return 0, ErrTruncated
	case last == gcmTagLen && chunks > 1:
		return 0, fmt.Errorf("the body ends in an empty chunk no writer produces: %w", ErrContent)
	}
	return body - chunks*gcmTagLen, nil
}

// FileHead is the opened header of one folder file. Every save makes a new
// file key and seals it anew, so the header names the content: two files with
// one header hold the same bytes.
type FileHead struct {
	raw     [headerLen]byte
	content cipher.AEAD
	prefix  []byte
	log2    int
	stream  bool
}

// OpenFileHead opens the first HeaderLen bytes of a file with the folder key;
// previous is the prior one of a folder mid re-key, or nil. head is shorter
// only when the file is.
func OpenFileHead(head, fmk, previous []byte) (*FileHead, error) {
	if !HasMagic(head) {
		return nil, ErrNotEncrypted
	}
	if len(head) < headerLen {
		return nil, ErrTruncated
	}
	h := &FileHead{raw: [headerLen]byte(head)}
	switch head[8] {
	case fileVersion:
	case fileVersionStream:
		s, err := parseStreamHeader(h.raw[:])
		if err != nil {
			return nil, err
		}
		h.stream, h.prefix, h.log2 = true, s.prefix, s.log2
	default:
		return nil, &UnsupportedError{Features: []string{fmt.Sprintf("encrypted-file version %d", head[8])}}
	}
	dek, ok := unwrapDEK(fmk, previous, h.raw[wrapIVOff:wrapIVOff+ivLen], h.raw[wrappedDEKOff:wrappedDEKOff+wrappedDEKLen])
	if !ok {
		return nil, ErrFileKey
	}
	defer clear(dek)
	var err error
	h.content, err = newGCM(dek)
	return h, err
}

// ID names the content.
func (h *FileHead) ID() [HeaderLen]byte { return h.raw }

// Stream reports whether the content can be opened a chunk at a time (0x02).
// The other kind is one message: nothing of it is known to be good before all
// of it is there.
func (h *FileHead) Stream() bool { return h.stream }

// PlainSize is how long the content is of this file, stored bytes long. What
// it says is proved by the last chunk (StreamBody), or by opening the whole.
func (h *FileHead) PlainSize(stored int64) (int64, error) {
	if h.stream {
		return streamPlainSize(stored-headerLen, h.log2)
	}
	n := stored - headerLen - gcmTagLen
	if n < 0 {
		return 0, ErrTruncated
	}
	if n > MaxOneShot {
		return 0, fmt.Errorf("a version 1 file larger than the one-shot limit: %w", ErrContent)
	}
	return n, nil
}

// OpenWhole opens a 0x01 file, header included. It decrypts in place: data is
// the content afterwards, and nothing of use when it fails.
func (h *FileHead) OpenWhole(data []byte) ([]byte, error) {
	if h.stream || len(data) < headerLen+gcmTagLen {
		return nil, ErrTruncated
	}
	body := data[headerLen:]
	plain, err := h.content.Open(body[:0], h.raw[dataIVOff:dataIVOff+ivLen], body, nil)
	if err != nil {
		return nil, ErrContent
	}
	return plain, nil
}

// Body is the content of a 0x02 file, size bytes long.
func (h *FileHead) Body(size int64) *StreamBody {
	return &StreamBody{g: h.content, prefix: h.prefix, log2: h.log2, size: size}
}

// StreamBody opens parts of a STREAM body whose length is known.
type StreamBody struct {
	g      cipher.AEAD
	prefix []byte
	log2   int
	size   int64
}

// NewStreamBody is the body EncryptStream wrote with the same arguments.
func NewStreamBody(dek, prefix []byte, log2 int, size int64) (*StreamBody, error) {
	if !ValidChunkLog2(log2) || len(prefix) != streamPrefixLen {
		return nil, errors.New("e2e: not a STREAM body's parameters")
	}
	g, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	return &StreamBody{g: g, prefix: prefix, log2: log2, size: size}, nil
}

// Span is the part of the body, from its first byte, that holds the chunks of
// the content [off, off+length), which lies inside it. A length of 0 is the
// chunk off is in.
func (b *StreamBody) Span(off, length int64) (from, n int64) {
	full := int64(1)<<b.log2 + gcmTagLen
	first, last := off>>b.log2, (off+max(length, 1)-1)>>b.log2
	return first * full, min((last+1)*full, StreamCiphertextSize(b.size, b.log2)) - first*full
}

// Open is the content [off, off+length), from the Span of it. It decrypts in
// place. Nothing is answered unless every chunk it touches is genuine.
func (b *StreamBody) Open(ct []byte, off, length int64) ([]byte, error) {
	if _, n := b.Span(off, length); int64(len(ct)) != n {
		return nil, fmt.Errorf("e2e: %d bytes of a span of %d", len(ct), n)
	}
	full := 1<<b.log2 + gcmTagLen
	end := max(b.size-1, 0) >> b.log2 // the last chunk
	first := off >> b.log2
	out := ct[:0]
	for i := first; len(ct) > 0; i++ {
		sealed := ct[:min(full, len(ct))]
		ct = ct[len(sealed):]
		// The last one is tried as a middle one when it fails, and that spoils
		// what it was decrypted in.
		var again []byte
		if i == end {
			again = append(again, sealed...)
		}
		plain, err := b.g.Open(sealed[:0], streamNonce(b.prefix, uint32(i), i == end), sealed, nil)
		if err != nil {
			if i == end {
				if _, err := b.g.Open(again[:0], streamNonce(b.prefix, uint32(i), false), again, nil); err == nil {
					return nil, ErrTruncated // there was more after it
				}
			}
			return nil, fmt.Errorf("chunk %d failed authentication (damaged, reordered, truncated or extended): %w", i, ErrContent)
		}
		out = append(out, plain...) // moves it down over the tags
	}
	skip := off - first<<b.log2
	return out[skip : skip+length], nil
}
