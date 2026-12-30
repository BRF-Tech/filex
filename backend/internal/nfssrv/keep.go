package nfssrv

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/writehook"
)

const (
	// oneSave is how long after an NFS write to a file the next one still
	// belongs to the same save.
	oneSave = time.Minute
	// savesMax bounds how many files are remembered.
	savesMax = 10000
)

// saves remembers when each file was last written over NFS.
//
// ⚠ An NFS client has no "save": it sends a file in pieces, and every piece is
// a whole write here (file.Close). A version before each would be a copy of
// the file for every megabyte of it, and all but the first would be of a file
// half written. So only the first write after a minute of quiet keeps one.
type saves struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// first reports whether a write to key at now begins a save.
func (s *saves) first(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, seen := s.last[key]
	return !seen || now.Sub(at) >= oneSave
}

// wrote records a write to key.
func (s *saves) wrote(key string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		s.last = map[string]time.Time{}
	}
	if _, seen := s.last[key]; !seen && len(s.last) >= savesMax {
		for k, at := range s.last {
			if now.Sub(at) >= oneSave {
				delete(s.last, k)
			}
		}
		// All of them within the minute: forgetting them costs a version too
		// many, never one too few.
		if len(s.last) >= savesMax {
			clear(s.last)
		}
	}
	s.last[key] = now
}

// keepReplaced keeps what the write about to happen replaces, when it is the
// first of a save (saves) and the storage keeps versions of these writes.
func (h *file) keepReplaced(ctx context.Context) error {
	if !h.fs.srv.saves.first(h.saveKey(), time.Now()) {
		return nil
	}
	return writehook.BeforeProtocolOverwrite(ctx, h.target.Storage, h.target.Rel)
}

func (h *file) saveKey() string {
	return strconv.FormatInt(h.target.Storage.ID, 10) + ":" + h.target.Rel
}
