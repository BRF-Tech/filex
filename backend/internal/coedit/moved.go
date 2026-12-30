package coedit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// A session goes where its file goes (#630). It is found by its file's storage
// and path, so before this a renamed file left its session behind: whoever
// opened the file next started another one, and a member's save named a file
// that was no longer there, or by then somebody else's.

// Move is a file or a folder that filex itself moved, from one name to
// another; the bytes are at the new one.
type Move struct {
	FromStorage int64
	From        string
	ToStorage   int64
	To          string
	// Resign answers the signature of a session's file at its new place, when
	// it is still the version sig says, else sig: then the next save finds
	// that the file was changed outside the session. from and to are paths.
	Resign func(ctx context.Context, from, to, sig string) string
}

// follow is where rel is after the move, "" when the move did not carry it.
func (m Move) follow(rel string) (string, bool) {
	from, to := strings.Trim(m.From, "/"), strings.Trim(m.To, "/")
	if rel == from {
		return to, true
	}
	if from != "" && strings.HasPrefix(rel, from+"/") {
		return to + rel[len(from):], true
	}
	return rel, false
}

// atHome reports whether s is the session of the file at its path. One whose
// file was replaced by another that has a session of its own is not (Moved).
func atHome(s *model.CoEditSession) bool { return s.DocKey == DocKey(s.StorageID, s.Path) }

// Moved takes the sessions of a moved file, or of the files below a moved
// folder, along. A session of what stood at the new name before keeps its
// members and its work, but nobody else gets into it, and its next save finds
// the file changed.
func (r *Relay) Moved(ctx context.Context, m Move) error {
	all, err := r.store.ListCoEditSessionsIn(ctx, m.FromStorage)
	if err != nil {
		return err
	}
	var failed error
	for _, s := range all {
		_, file := m.follow(s.Path)
		_, savedTo := m.follow(s.SavedTo)
		if s.SavedTo == "" {
			savedTo = false
		}
		if !file && !savedTo {
			continue
		}
		var was, now model.CoEditSession
		err := r.change(ctx, s.SID, func(ctx context.Context, s *model.CoEditSession) (bool, error) {
			was = *s
			if err := r.follow(ctx, s, m); err != nil {
				return false, err
			}
			now = *s
			return true, nil
		})
		if err != nil {
			if !errors.Is(err, ErrNoSession) {
				failed = errors.Join(failed, err)
			}
			continue
		}
		if atHome(&was) && (was.Path != now.Path || was.StorageID != now.StorageID) {
			r.moveLock(ctx, was.StorageID, was.Path, &now)
		}
	}
	return failed
}

func (r *Relay) follow(ctx context.Context, s *model.CoEditSession, m Move) error {
	if s.StorageID != m.FromStorage {
		return nil
	}
	home := atHome(s)
	path, file := m.follow(s.Path)
	savedTo, saved := m.follow(s.SavedTo)
	saved = saved && s.SavedTo != ""
	resign := func(from, to string, sig *string) {
		if *sig != "" && m.Resign != nil {
			*sig = m.Resign(ctx, from, to, *sig)
		}
	}
	switch {
	case s.SavedTo != "" && file != saved && m.ToStorage != m.FromStorage:
		// The file and the one beside it its saves went to are on two storages
		// now. The next save is again one over the file itself, or beside it.
		if file {
			resign(s.Path, path, &s.BaseSig)
		}
		s.SavedTo, s.SavedSig = "", ""
	case s.SavedTo != "":
		if file {
			resign(s.Path, path, &s.BaseSig)
		}
		if saved {
			resign(s.SavedTo, savedTo, &s.SavedSig)
			s.SavedTo = savedTo
		}
	default:
		resign(s.Path, path, &s.BaseSig)
		resign(s.Path, path, &s.SavedSig)
	}
	if !file {
		return nil
	}
	if home {
		doc := DocKey(m.ToStorage, path)
		there, err := r.store.GetCoEditSessionByDoc(ctx, doc)
		if err != nil {
			return err
		}
		if there != nil && there.SID != s.SID {
			setAside(there)
			ok, err := r.store.UpdateCoEditSession(ctx, there, there.Rev)
			if err != nil {
				return err
			}
			if !ok {
				return errLost
			}
		}
		s.ScopeDoc = s.Scope()
		s.DocKey = doc
	}
	s.StorageID, s.Path = m.ToStorage, path
	return nil
}

// setAside takes a session off its file: nobody finds it by the file any more.
func setAside(s *model.CoEditSession) {
	s.ScopeDoc = s.Scope()
	h := sha256.Sum256([]byte("coedit-aside:" + s.SID))
	s.DocKey = hex.EncodeToString(h[:])
}
