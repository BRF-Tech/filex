package e2eview

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync"

	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
)

// Contents that had to be fetched whole (0x01) and are read in pieces. They
// are kept on this computer's disk, encrypted again under a key only this
// process has and in chunks, so a piece can be opened by itself.

type contentID = [e2edecrypt.HeaderLen]byte

type wholes struct {
	dir   string
	limit int64
	// fetching bounds how many are in memory at once: each may be 200 MB.
	fetching chan struct{}

	mu    sync.Mutex
	m     map[contentID]*whole
	clock int64
}

type whole struct {
	folder *Folder
	size   int64
	used   int64
	turn   chan struct{} // held by whoever fetches it

	mu   sync.RWMutex // read-held while a piece is read
	file *os.File
	body *e2edecrypt.StreamBody
	gone bool
}

func newWholes(dir string, limit int64) *wholes {
	return &wholes{dir: dir, limit: limit, fetching: make(chan struct{}, 2), m: map[contentID]*whole{}}
}

func (w *wholes) has(id contentID) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.m[id] != nil
}

// read is [off, off+length) of the content id, fetched with fill by the first
// who asks.
func (w *wholes) read(ctx context.Context, f *Folder, id contentID, size, off, length int64, fill func(context.Context) ([]byte, error)) ([]byte, error) {
	for {
		e := w.entry(f, id, size)
		if err := w.fetch(ctx, e, fill); err != nil {
			return nil, err
		}
		b, err := e.read(off, length)
		if !errors.Is(err, errGone) {
			return b, err
		}
	}
}

var errGone = errors.New("e2eview: dropped meanwhile")

func (w *wholes) entry(f *Folder, id contentID, size int64) *whole {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.clock++
	e := w.m[id]
	if e == nil {
		e = &whole{folder: f, size: size, turn: make(chan struct{}, 1)}
		w.m[id] = e
	}
	e.used = w.clock
	return e
}

func (w *wholes) fetch(ctx context.Context, e *whole, fill func(context.Context) ([]byte, error)) error {
	for _, sem := range []chan struct{}{e.turn, w.fetching} {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return ctx.Err()
		}
		e.mu.RLock()
		done := e.file != nil || e.gone
		e.mu.RUnlock()
		if done {
			return nil
		}
	}
	plain, err := fill(ctx)
	if err != nil {
		return err
	}
	defer clear(plain)
	file, body, err := w.seal(plain)
	if err != nil {
		return err
	}
	e.mu.Lock()
	if e.gone { // locked meanwhile
		e.mu.Unlock()
		discard(file)
		return nil
	}
	e.file, e.body = file, body
	e.mu.Unlock()
	w.trim(e)
	return nil
}

func (w *wholes) seal(plain []byte) (*os.File, *e2edecrypt.StreamBody, error) {
	secret := make([]byte, 32+7)
	if _, err := rand.Read(secret); err != nil {
		return nil, nil, err
	}
	key, prefix, size := secret[:32], secret[32:], int64(len(plain))
	defer clear(key)
	body, err := e2edecrypt.NewStreamBody(key, prefix, e2edecrypt.StreamChunkLog2, size)
	if err != nil {
		return nil, nil, err
	}
	file, err := os.CreateTemp(w.dir, "filex-view-*")
	if err != nil {
		return nil, nil, err
	}
	_ = os.Remove(file.Name()) // where an open file may lose its name; else discard does it
	if _, err := e2edecrypt.EncryptStream(file, bytes.NewReader(plain), key, prefix, e2edecrypt.StreamChunkLog2, size); err != nil {
		discard(file)
		return nil, nil, err
	}
	return file, body, nil
}

func discard(file *os.File) {
	_ = file.Close()
	_ = os.Remove(file.Name())
}

func (e *whole) read(off, length int64) ([]byte, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.gone {
		return nil, errGone
	}
	from, n := e.body.Span(off, length)
	ct := make([]byte, n)
	if _, err := e.file.ReadAt(ct, from); err != nil {
		return nil, err
	}
	return e.body.Open(ct, off, length)
}

func (e *whole) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gone = true
	if e.file != nil {
		discard(e.file)
		e.file = nil
	}
}

// trim drops the contents nobody has read for longest, except keep.
func (w *wholes) trim(keep *whole) {
	var out []*whole
	w.mu.Lock()
	total := int64(0)
	for _, e := range w.m {
		total += e.size
	}
	for total > w.limit {
		var id contentID
		var oldest *whole
		for i, e := range w.m {
			if e != keep && (oldest == nil || e.used < oldest.used) {
				id, oldest = i, e
			}
		}
		if oldest == nil {
			break
		}
		delete(w.m, id)
		total -= oldest.size
		out = append(out, oldest)
	}
	w.mu.Unlock()
	for _, e := range out {
		e.close()
	}
}

// drop drops a folder's contents; nil is everybody's.
func (w *wholes) drop(f *Folder) {
	var out []*whole
	w.mu.Lock()
	for id, e := range w.m {
		if f == nil || e.folder == f {
			delete(w.m, id)
			out = append(out, e)
		}
	}
	w.mu.Unlock()
	for _, e := range out {
		e.close()
	}
}
