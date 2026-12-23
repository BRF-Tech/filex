package staging

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The running digest.
//
// A file uploaded in order is hashed as its parts arrive: the manifest keeps
// the state of a SHA-256 over parts 1..Hashed (RunState), and each part that
// continues the run carries the state forward. The commit then knows the
// file's digest without reading the file again, which on a file of several
// gigabytes is minutes inside one request: longer than a reverse proxy waits.
//
// A part that does not continue the run (out of order, sent in parallel with
// another, or a part already hashed sent again with different bytes) stops
// it for good (RunBroken). That upload's digest is computed from the staged
// bytes after the commit, in the background.

// PendingPart is a part whose bytes are on disk in the upload's directory but
// not yet in its manifest: StagePart writes it, PlacePart records it. Discard
// removes it if it was never placed.
type PendingPart struct {
	id   string
	n    int
	tmp  string
	size int64
	md5  string

	// The running digest this part continues, as it stood when the part
	// began, and the state with the part's bytes added; nil when the part did
	// not continue the run then.
	fromHashed int
	from       []byte
	state      []byte
}

// N is the part's number.
func (p *PendingPart) N() int { return p.n }

// Discard removes the part's bytes unless PlacePart has taken them.
func (p *PendingPart) Discard() {
	if p != nil && p.tmp != "" {
		_ = os.Remove(p.tmp)
	}
}

// StagePart writes part n of a fixed-grid upload to a temporary file in the
// upload's directory, outside every lock: a part can take minutes to arrive,
// and nothing about the upload has to wait for it. The part is not in the
// manifest until PlacePart.
//
// With digest set, a part that continues the running digest is hashed on its
// way to disk.
func (a *Area) StagePart(id string, n int, r io.Reader, want int64, digest bool) (*PendingPart, error) {
	return a.stagePart(id, n, r, want, digest, false)
}

// StageNext writes the part that comes next, from a body that may end
// anywhere. A body that ends before the part does fails with ErrShortPart like
// any other short part, but its bytes are KEPT beside the parts, and the next
// call goes on after them: ResumeAt says where that is. It is what a client
// that sends the whole file in one request needs (upload_resumable.go) - its
// connection drops at a byte, not at a part's edge.
//
// One caller at a time per upload: two would each continue the same kept
// bytes. The offset never goes back, whoever wins.
func (a *Area) StageNext(id string, r io.Reader) (*PendingPart, error) {
	m, err := a.Manifest(id)
	if err != nil {
		return nil, err
	}
	n := m.nextPart()
	if f, err := os.Open(a.tailPath(id, n)); err == nil {
		defer f.Close()
		r = io.MultiReader(f, r)
	}
	return a.stagePart(id, n, r, m.ExpectedPartSize(n), true, true)
}

// ResumeAt is the byte the client sends next: the parts that are whole, and
// what StageNext kept of the one after them.
func (a *Area) ResumeAt(id string) (int64, error) {
	m, err := a.Manifest(id)
	if err != nil {
		return 0, err
	}
	off := m.Offset()
	if fi, err := os.Stat(a.tailPath(id, m.nextPart())); err == nil && off+fi.Size() <= m.TotalSize {
		off += fi.Size()
	}
	return off, nil
}

func (a *Area) tailPath(id string, n int) string {
	return filepath.Join(a.Dir(id), fmt.Sprintf("tail-%06d", n))
}

// nextPart is the first part that is not there.
func (m *Manifest) nextPart() int {
	for n := 1; ; n++ {
		if _, ok := m.Part(n); !ok {
			return n
		}
	}
}

func (a *Area) stagePart(id string, n int, r io.Reader, want int64, digest, keep bool) (*PendingPart, error) {
	dir := a.Dir(id)
	if dir == "" {
		return nil, ErrBadID
	}
	m, err := a.Manifest(id)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > m.PartCount() {
		return nil, fmt.Errorf("%w: part %d outside 1..%d", ErrBadPart, n, m.PartCount())
	}
	if exp := m.ExpectedPartSize(n); want != exp {
		return nil, fmt.Errorf("%w: part %d must be %d bytes, got %d", ErrBadPart, n, exp, want)
	}

	p := &PendingPart{id: id, n: n}
	var run *runningDigest
	if digest && !m.RunBroken && m.Hashed == n-1 {
		if run, err = resumeRun(m.RunState); err != nil {
			run = nil
		} else {
			p.fromHashed, p.from = m.Hashed, m.RunState
		}
	}

	tmp, err := os.CreateTemp(dir, fmt.Sprintf(".part-%06d-*.tmp", n))
	if err != nil {
		return nil, fmt.Errorf("%w: part temp: %w", ErrDiskWrite, err)
	}
	p.tmp = tmp.Name()
	placed := false
	// Discipline for our own temp files, the same one the multipart handlers
	// owe /tmp: on every path out of here but success the temp file is gone.
	defer func() {
		if !placed {
			p.Discard()
		}
	}()

	sum := md5.New()
	var file io.Writer = tmp
	if a.partOut != nil {
		file = a.partOut(tmp)
	}
	out := io.MultiWriter(file, sum)
	if run != nil {
		out = io.MultiWriter(file, sum, run.h)
	}
	// ⚠ A kept part stops at its own last byte: what follows is the next
	// part's, on the same body.
	limit := want + 1
	if keep {
		limit = want
	}
	body := &bodyReader{r: r}
	written, copyErr := io.Copy(out, io.LimitReader(body, limit))
	// ⚠ Two different failures: a body that broke is sent again from where it
	// stopped, a disk that is full takes it no better the second time.
	if copyErr != nil && body.err == nil {
		copyErr = fmt.Errorf("%w: part %d: %w", ErrDiskWrite, n, copyErr)
	}
	if keep && written < want && !errors.Is(copyErr, ErrDiskWrite) {
		err := fmt.Errorf("%w: part %d has %d of %d bytes", ErrShortPart, n, written, want)
		if copyErr != nil {
			err = fmt.Errorf("%w: %w: %w", err, ErrBodyBroke, copyErr)
		}
		syncErr := tmp.Sync()
		if cerr := tmp.Close(); syncErr != nil || cerr != nil || written == 0 {
			return nil, err
		}
		if rerr := os.Rename(p.tmp, a.tailPath(id, n)); rerr == nil {
			p.tmp = ""
		}
		return nil, err
	}
	if copyErr != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("staging: write part: %w", copyErr)
	}
	if written != want {
		_ = tmp.Close()
		return nil, fmt.Errorf("%w: part %d expected %d bytes, received %d", ErrShortPart, n, want, written)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("%w: sync: %w", ErrDiskWrite, err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("%w: close: %w", ErrDiskWrite, err)
	}
	p.size = written
	p.md5 = hex.EncodeToString(sum.Sum(nil))
	if run != nil {
		if p.state, err = run.state(); err != nil {
			p.state = nil
		}
	}
	placed = true
	return p, nil
}

// bodyReader remembers whether it was the body that failed.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// PlacePart moves a staged part into place and records it in the manifest,
// carrying the running digest forward when the part continues it.
func (a *Area) PlacePart(p *PendingPart) (*Manifest, error) {
	dir := a.Dir(p.id)
	if dir == "" {
		return nil, ErrBadID
	}
	lock := a.lockFor(p.id)
	lock.Lock()
	defer lock.Unlock()

	// Re-read under the lock: another part may have landed meanwhile.
	m, err := a.Manifest(p.id)
	if err != nil {
		return nil, err
	}
	if err := os.Rename(p.tmp, partPath(dir, p.n)); err != nil {
		return nil, fmt.Errorf("staging: place part: %w", err)
	}
	p.tmp = ""
	_ = os.Remove(a.tailPath(p.id, p.n))
	part := Part{N: p.n, Size: p.size, MD5: p.md5}
	var before *Part
	for i := range m.Parts {
		if m.Parts[i].N == p.n {
			prev := m.Parts[i]
			before = &prev
			m.Parts[i] = part
			break
		}
	}
	if before == nil {
		m.Parts = append(m.Parts, part)
	}
	m.advanceRun(p, before)
	if err := a.writeManifest(dir, m); err != nil {
		return nil, err
	}
	return m, nil
}

// advanceRun carries the running digest over part p, or stops it.
func (m *Manifest) advanceRun(p *PendingPart, before *Part) {
	switch {
	case m.RunBroken:
	case p.n <= m.Hashed:
		// A part already in the digest, sent again: a resumed client or a
		// response that never arrived. The same bytes keep the digest; other
		// bytes make it wrong.
		if before == nil || before.MD5 != p.md5 || before.Size != p.size {
			m.stopRun()
		}
	case p.n == m.Hashed+1 && p.state != nil && p.fromHashed == m.Hashed && bytes.Equal(p.from, m.RunState):
		m.RunState, m.Hashed = p.state, p.n
	default:
		m.stopRun()
	}
}

func (m *Manifest) stopRun() {
	m.RunBroken, m.RunState, m.Hashed = true, nil, 0
}

// SHA256 is the upload's SHA-256 when it is known without reading the
// staged bytes: the digest the commit sealed (SetDigest), or the running
// digest of a complete upload whose parts all arrived in order. "" otherwise.
func (m *Manifest) SHA256() string {
	if m.Digest != "" {
		return m.Digest
	}
	if m.Variable || m.RunBroken || !m.Complete() {
		return ""
	}
	if m.TotalSize == 0 {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:])
	}
	if m.Hashed != m.PartCount() {
		return ""
	}
	run, err := resumeRun(m.RunState)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(run.h.Sum(nil))
}

// SetDigest seals the upload's SHA-256, as the commit established it, into its
// manifest: the transfer binds that digest to the stored file, and never one
// read from the file's catalogue row, which a later upload to the same path
// may already have changed.
func (a *Area) SetDigest(id, digest string) error {
	dir := a.Dir(id)
	if dir == "" {
		return ErrBadID
	}
	lock := a.lockFor(id)
	lock.Lock()
	defer lock.Unlock()
	m, err := a.Manifest(id)
	if err != nil {
		return err
	}
	if m.Digest == digest {
		return nil
	}
	m.Digest = digest
	return a.writeManifest(dir, m)
}

// runningDigest is a SHA-256 that can be saved between parts.
type runningDigest struct {
	h interface {
		io.Writer
		Sum([]byte) []byte
		encoding.BinaryMarshaler
		encoding.BinaryUnmarshaler
	}
}

func resumeRun(state []byte) (*runningDigest, error) {
	h, ok := sha256.New().(interface {
		io.Writer
		Sum([]byte) []byte
		encoding.BinaryMarshaler
		encoding.BinaryUnmarshaler
	})
	if !ok {
		return nil, fmt.Errorf("staging: sha256 state cannot be saved")
	}
	if len(state) > 0 {
		if err := h.UnmarshalBinary(state); err != nil {
			return nil, fmt.Errorf("staging: running digest: %w", err)
		}
	}
	return &runningDigest{h: h}, nil
}

func (r *runningDigest) state() ([]byte, error) { return r.h.MarshalBinary() }
