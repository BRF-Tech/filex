package filesum

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"strings"
)

// Declared is the digest a client says its upload has. The zero value
// declares nothing.
type Declared struct {
	// Algo is "sha256" or "md5", Hex the digest in lower case.
	Algo, Hex string
}

// ErrBadDeclared is a declared digest that is not one.
var ErrBadDeclared = errors.New("the declared checksum is not valid")

// MismatchError is an upload whose bytes are not the ones the client declared.
// Its text is the client's own input and the digest of its own bytes.
type MismatchError struct {
	Declared Declared
	Got      string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("hash mismatch: declared %s, received %s", e.Declared.Hex, e.Got)
}

// Parse reads "sha256:<hex>", "md5:<hex>" or a bare SHA-256 in hex. "" is
// nothing declared.
func Parse(s string) (Declared, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Declared{}, nil
	}
	algo, digest, found := strings.Cut(s, ":")
	if !found {
		algo, digest = "sha256", s
	}
	d := Declared{Algo: strings.ToLower(strings.TrimSpace(algo)), Hex: strings.ToLower(strings.TrimSpace(digest))}
	h := d.NewHash()
	if h == nil {
		return Declared{}, fmt.Errorf("%w: unsupported hash algorithm %q (sha256, md5)", ErrBadDeclared, algo)
	}
	if raw, err := hex.DecodeString(d.Hex); err != nil || len(raw) != h.Size() {
		return Declared{}, fmt.Errorf("%w: hash must be hex, %d characters for %s", ErrBadDeclared, h.Size()*2, d.Algo)
	}
	return d, nil
}

// FromRequest reads what an upload request declares about its body: the
// `hash` query parameter, or RFC 9530's Content-Digest header
// (`sha-256=:<base64>:`). An algorithm of that header filex does not check is
// ignored, as the RFC asks.
func FromRequest(r *http.Request) (Declared, error) {
	if q := r.URL.Query().Get("hash"); q != "" {
		return Parse(q)
	}
	for _, item := range strings.Split(strings.Join(r.Header.Values("Content-Digest"), ","), ",") {
		name, value, ok := strings.Cut(strings.TrimSpace(item), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "sha-256") {
			continue
		}
		value, _, _ = strings.Cut(strings.TrimSpace(value), ";")
		raw, err := base64.StdEncoding.DecodeString(strings.Trim(strings.TrimSpace(value), ":"))
		if err != nil || len(raw) != sha256.Size {
			return Declared{}, fmt.Errorf("%w: Content-Digest", ErrBadDeclared)
		}
		return Declared{Algo: "sha256", Hex: hex.EncodeToString(raw)}, nil
	}
	return Declared{}, nil
}

// None reports that nothing was declared.
func (d Declared) None() bool { return d.Hex == "" }

// String is the form Parse reads.
func (d Declared) String() string {
	if d.None() {
		return ""
	}
	return d.Algo + ":" + d.Hex
}

// NewHash is a hash of the declared algorithm, nil for one filex does not check.
func (d Declared) NewHash() hash.Hash {
	switch d.Algo {
	case "sha256":
		return sha256.New()
	case "md5":
		return md5.New()
	}
	return nil
}

// Is compares the declared digest with the SHA-256 of what arrived. known is
// false when the declaration is of another algorithm and says nothing here.
func (d Declared) Is(sha string) (same, known bool) {
	return d.Hex == sha, d.Algo == "sha256"
}

// checkedBody is a body Check read to its end: whole, rewound, its digest
// known.
type checkedBody struct {
	io.ReadSeeker
	sum  string
	size int64
}

// spoolLimit is how much of a body that cannot rewind Check keeps in memory.
const spoolLimit = 8 << 20

// Sum hashes body while it is read, for a caller whose bytes are not yet
// where they would replace anything. sum compares them with d once the body
// was read, and answers their SHA-256.
func (d Declared) Sum(body io.Reader) (watched io.Reader, sum func() (string, error)) {
	h := sha256.New()
	watched = io.TeeReader(body, h)
	// The same digest twice would be two passes for one answer.
	if own := d.NewHash(); own != nil && d.Algo != "sha256" {
		return io.TeeReader(watched, own), func() (string, error) {
			return hex.EncodeToString(h.Sum(nil)), d.Match(own.Sum(nil))
		}
	}
	return watched, func() (string, error) {
		raw := h.Sum(nil)
		return hex.EncodeToString(raw), d.Match(raw)
	}
}

// Match compares sum, a digest NewHash's hash came to, with d.
func (d Declared) Match(sum []byte) error {
	if got := hex.EncodeToString(sum); !d.None() && got != d.Hex {
		return &MismatchError{Declared: d, Got: got}
	}
	return nil
}

// Verify reads body to its end and compares it with d. It answers the SHA-256.
func Verify(d Declared, body io.Reader) (string, error) {
	watched, sum := d.Sum(body)
	if _, err := io.Copy(io.Discard, watched); err != nil {
		return "", err
	}
	got, err := sum()
	if err != nil {
		return "", err
	}
	return got, nil
}

// Verified is body with the SHA-256 Verify answered for these size bytes:
// Write does not hash it again. sum "" is body as it is.
func Verified(body io.ReadSeeker, sum string, size int64) io.Reader {
	if sum == "" {
		return body
	}
	return &checkedBody{ReadSeeker: body, sum: sum, size: size}
}

type declaredKey struct{}

// WithDeclared carries what a request declares about the one body it uploads
// to the write that takes it (DeclaredIn).
func WithDeclared(ctx context.Context, d Declared) context.Context {
	if d.None() {
		return ctx
	}
	return context.WithValue(ctx, declaredKey{}, d)
}

// DeclaredIn is what WithDeclared put on ctx.
func DeclaredIn(ctx context.Context) Declared {
	d, _ := ctx.Value(declaredKey{}).(Declared)
	return d
}

// Check compares body, size bytes, with what the client declared, BEFORE any
// of it is written: a driver that writes in place (a local disk, SFTP, SMB)
// has replaced the file by the time a digest computed while writing is known.
// It answers the body to write, which Write does not hash again; release
// frees what holds it, and is never nil. With nothing declared the body comes
// back as it is and is hashed while it is written.
//
// The refusal is a *MismatchError.
func Check(d Declared, body io.Reader, size int64) (checked io.Reader, release func(), err error) {
	release = func() {}
	if d.None() {
		return body, release, nil
	}
	rs, ok := body.(io.ReadSeeker)
	if ok {
		if _, serr := rs.Seek(0, io.SeekCurrent); serr != nil {
			ok = false
		}
	}
	if !ok {
		held, drop, serr := spool(body)
		if serr != nil {
			return nil, release, serr
		}
		rs, release = held, drop
	}
	fail := func(err error) (io.Reader, func(), error) {
		release()
		return nil, func() {}, err
	}
	at, err := rs.Seek(0, io.SeekCurrent)
	if err != nil {
		return fail(err)
	}
	sum, err := Verify(d, rs)
	if err != nil {
		return fail(err)
	}
	end, err := rs.Seek(0, io.SeekCurrent)
	if err != nil {
		return fail(err)
	}
	if _, err := rs.Seek(at, io.SeekStart); err != nil {
		return fail(err)
	}
	if size >= 0 && end-at != size {
		// The driver is told a length that is not the body's; it says so.
		return rs, release, nil
	}
	return Verified(rs, sum, end-at), release, nil
}

// spool keeps a body that cannot rewind: in memory while it is small, in a
// temporary file above that.
func spool(body io.Reader) (io.ReadSeeker, func(), error) {
	head, err := io.ReadAll(io.LimitReader(body, spoolLimit+1))
	if err != nil {
		return nil, nil, err
	}
	if len(head) <= spoolLimit {
		return bytes.NewReader(head), func() {}, nil
	}
	tmp, err := os.CreateTemp("", "filex-sum-*")
	if err != nil {
		return nil, nil, err
	}
	drop := func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}
	if _, err = tmp.Write(head); err == nil {
		_, err = io.Copy(tmp, body)
	}
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		drop()
		return nil, nil, err
	}
	return tmp, drop, nil
}
