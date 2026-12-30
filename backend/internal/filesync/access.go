package filesync

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"sync"
)

// ── what the server last said this account may do ────────────────────────
//
// Without a server nobody can ask whether a folder may be written into, or be
// seen at all, so every pass writes down what the listings said:
// access/<pair-id>.json. The window offers by it, `filex sync do` refuses by
// it, and a pair the server refused is not shown from the disk any more. The
// server still has the last word when it is back.

// ErrRefused marks an answer that says no to this account (HTTP 403), or to
// what was asked, for a reason that asking again does not change.
var ErrRefused = errors.New("the server refused")

// Access is what the server last said about one pair.
type Access struct {
	// Refused: the pair's own folder was refused.
	Refused bool `json:"refused,omitempty"`
	// ReadOnly are the folders (server names, "" = the pair's own) from which
	// down nothing may be written, Writable the ones below them where it may.
	ReadOnly []string `json:"read_only,omitempty"`
	Writable []string `json:"writable,omitempty"`
}

// CanWrite reports whether the server's folder dir could be written into.
func (a Access) CanWrite(dir string) bool {
	if a.Refused {
		return false
	}
	for p := dir; ; p = parentDir(p) {
		for _, w := range a.Writable {
			if w == p {
				return true
			}
		}
		for _, r := range a.ReadOnly {
			if r == p {
				return false
			}
		}
		if p == "" {
			return true
		}
	}
}

// LoadAccess reads it; nothing written down is nothing refused.
func (s *Store) LoadAccess(pairID string) Access {
	var a Access
	if raw, err := os.ReadFile(s.path("access", pairID+".json")); err == nil {
		_ = json.Unmarshal(raw, &a)
	}
	return a
}

func (s *Store) saveAccess(pairID string, a Access) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(s.path("access", pairID+".json")); err == nil && string(old) == string(raw) {
		return nil
	}
	return writeAtomic(s.path("access", pairID+".json"), raw)
}

// accessNotes hears the listings of a pass.
type accessNotes struct {
	RemoteLister
	root string
	mu   sync.Mutex
	said map[string]bool // server rel → read only
	// refused: the pair's own folder was.
	refused bool
}

func (n *accessNotes) List(ctx context.Context, remote string) (*Listing, error) {
	l, err := n.RemoteLister.List(ctx, remote)
	if remote == n.root {
		n.mu.Lock()
		n.refused = errors.Is(err, ErrRefused)
		n.mu.Unlock()
	}
	if err == nil {
		if rel, ok := BelowRemote(n.root, remote); ok {
			n.mu.Lock()
			n.said[rel] = l.ReadOnly
			n.mu.Unlock()
		}
	}
	return l, err
}

// BelowRemote is where remote is below the server folder root, "" for the
// folder itself; false for anything outside it.
func BelowRemote(root, remote string) (string, bool) {
	if remote == root {
		return "", true
	}
	if rel := joinRemote(root, "x"); len(remote) >= len(rel) && remote[:len(rel)-1] == rel[:len(rel)-1] {
		return remote[len(rel)-1:], true
	}
	return "", false
}

// listener is the pair's server for the listings of a pass, listened to.
func (e *Engine) listener() RemoteLister {
	if e.notes == nil {
		e.notes = &accessNotes{RemoteLister: e.API, root: e.Pair.Remote, said: map[string]bool{}}
	}
	return e.notes
}

// writeAccess keeps what the pass heard. full: it listed the whole pair, so
// what it did not hear of is gone.
func (e *Engine) writeAccess(full bool) {
	if e.notes == nil {
		return
	}
	e.notes.mu.Lock()
	said := e.notes.said
	e.notes.said = map[string]bool{}
	e.notes.mu.Unlock()
	if len(said) == 0 {
		return
	}
	var a Access
	if !full {
		a = e.Store.LoadAccess(e.Pair.ID)
		a.Refused = false
	}
	dirs := make([]string, 0, len(said))
	for d := range said {
		dirs = append(dirs, d)
	}
	sort.Slice(dirs, func(i, j int) bool {
		if di, dj := depthOf(dirs[i]), depthOf(dirs[j]); di != dj {
			return di < dj
		}
		return dirs[i] < dirs[j]
	})
	for _, d := range dirs {
		a.ReadOnly, a.Writable = without(a.ReadOnly, d), without(a.Writable, d)
		if a.CanWrite(d) == said[d] { // what the folder above says is not so here
			if said[d] {
				a.ReadOnly = append(a.ReadOnly, d)
			} else {
				a.Writable = append(a.Writable, d)
			}
		}
	}
	if err := e.Store.saveAccess(e.Pair.ID, a); err != nil {
		e.logf("!! what the server allows was not written down: %v", err)
	}
}

func (e *Engine) noteRefused() {
	a := e.Store.LoadAccess(e.Pair.ID)
	a.Refused = true
	if err := e.Store.saveAccess(e.Pair.ID, a); err != nil {
		e.logf("!! what the server allows was not written down: %v", err)
	}
}

func without(list []string, x string) []string {
	out := list[:0]
	for _, v := range list {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}
