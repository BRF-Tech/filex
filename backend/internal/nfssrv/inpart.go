package nfssrv

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
)

// An encrypted file in an encrypted folder is not changed in part. Whatever
// encrypts makes the whole file anew, so a WRITE into one that is there is a
// program that knows nothing of the encryption: `echo >>`, an editor that
// saves in place. What it wrote would lie there readable, and the file would
// not open any more.
//
// ⚠ NFS never says that a file is finished, and the parts of a copy look the
// same. So a file made here may go on arriving until none of its parts came for
// arrivalStay, and as long as they do each is looked at: it brings what was
// not there yet, and it looks like ciphertext (e2e.CheckSealedPart).
type arrival struct {
	size int64
	have spans
	last time.Time
}

// arrivalStay is how long after its last part a file is finished.
var arrivalStay = time.Minute

const (
	// A client sends whole pages of a file until the last one: a file that
	// ends within a block has most likely ended, and a few bytes more are too
	// few to tell what they are.
	arrivalBlock = 512
	arrivalLeast = 128
	// arrivalBack is how much of what came before a part is looked at with it:
	// a text sent in two parts is as readable as one sent in one.
	arrivalBack = 256
)

// arrivalOf looks up whether the parts of the file that is there are coming.
func (h *file) arrivalOf() {
	if h.empty {
		return
	}
	head := make([]byte, min(h.size, int64(len(e2e.MagicPrefix))))
	if _, err := h.spool.ReadAt(head, 0); err != nil {
		return
	}
	h.sealed = e2e.HasEncryptedPrefix(head)
	v, ok := h.fs.srv.arriving.Load(h.key())
	if !ok {
		return
	}
	// Of another size, another door wrote it meanwhile.
	if a := v.(*arrival); a.size == h.size && time.Since(a.last) < arrivalStay {
		h.arrival, h.have = a, slices.Clone(a.have)
	}
}

// compare notes whether p, about to be written at off, changes bytes that came
// before it. The caller has the file's turn.
func (h *file) compare(p []byte, off int64) error {
	if !h.sealed || h.altered {
		return nil
	}
	there := h.have
	if h.arrival == nil {
		there = spans{{0, h.old}}
	}
	for _, s := range there {
		from, to := max(s.from, off), min(s.to, off+int64(len(p)), h.size)
		if from >= to {
			continue
		}
		was := make([]byte, to-from)
		if _, err := h.spool.ReadAt(was, from); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if !bytes.Equal(was, p[from-off:to-off]) {
			h.altered = true
			return nil
		}
	}
	return nil
}

// inPart refuses what this request makes of an encrypted file when that is not
// the file, or more of the one that is arriving. encryptedOnly judged the start.
func (h *file) inPart(ctx context.Context) error {
	if h.size == 0 || plaindoor.BelongsInEncrypted(h.target.Rel, nil) {
		return nil
	}
	if h.sealed && h.arrival == nil && !h.altered && h.size == h.old {
		return nil // a request that came twice
	}
	head := make([]byte, min(h.size, int64(len(e2e.MagicPrefix))))
	if _, err := h.spool.ReadAt(head, 0); err != nil {
		return err
	}
	if !e2e.HasEncryptedPrefix(head) {
		return nil // encryptedOnly let it be: no encrypted folder
	}
	refused := apierr.New("upload_not_encrypted", nil, plaindoor.ErrUploadNotEncrypted)
	bad := h.altered || !h.empty && h.arrival == nil || h.size < h.old ||
		!h.empty && h.old%arrivalBlock != 0 && h.size > h.old && h.size-h.old < arrivalLeast
	if !bad {
		from, to := h.from, h.to
		if h.empty {
			from, to = 0, h.size // the parts that waited for the start too
		}
		for _, s := range h.have {
			if s.to <= from || s.from >= to {
				continue
			}
			err := e2e.CheckSealedPart(h.spool, h.size, max(s.from, from-arrivalBack), min(s.to, to))
			if errors.Is(err, e2e.ErrNotSealed) {
				bad = true
			} else if err != nil {
				return err
			}
		}
	}
	if !bad && h.arrival != nil {
		return nil
	}
	enc, err := h.fs.srv.door().Inside(ctx, h.target.Storage.ID, h.target.Rel)
	if err != nil {
		return h.fs.encryptedOnly(h.target, err)
	}
	if !enc {
		return nil
	}
	if bad {
		return h.fs.encryptedOnly(h.target, refused)
	}
	h.arrival = &arrival{}
	return nil
}

// arrived notes that this request's parts are stored. The caller has the turn.
func (h *file) arrived() {
	s := h.fs.srv
	if h.arrival == nil || h.to == 0 {
		return
	}
	s.arriving.Store(h.key(), &arrival{size: h.size, have: h.have, last: time.Now()})
	s.arriving.Range(func(k, v any) bool {
		if time.Since(v.(*arrival).last) >= arrivalStay {
			s.arriving.CompareAndDelete(k, v)
		}
		return true
	})
}

// spans are parts of a file, in order and apart from each other.
type spans []span

type span struct{ from, to int64 }

func (s *spans) add(from, to int64) {
	if from >= to {
		return
	}
	out := make(spans, 0, len(*s)+1)
	for _, o := range *s {
		if o.to < from || o.from > to {
			out = append(out, o)
			continue
		}
		from, to = min(from, o.from), max(to, o.to)
	}
	out = append(out, span{from, to})
	slices.SortFunc(out, func(a, b span) int { return int(a.from - b.from) })
	*s = out
}
