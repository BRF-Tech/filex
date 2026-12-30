package coedit

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// The key of an encrypted folder changes while its files are being edited
// (#630). A session's key is sealed with the folder key, which the server does
// not have, so the page that changes the folder key does this, in this order:
//
//  1. it writes the folder's key file with both keys in it (the new one, and
//     the old one a page still opens with);
//  2. AskToSave: the members save, until a time; nobody joins meanwhile;
//  3. CloseForRekey: the members are out, told "rekeyed", and open the file
//     again, with the new key;
//  4. the session stays, empty, and nobody joins. The page opens its key with
//     the old folder key, seals it with the new one and hands it over: Reseal,
//     once for each. Also when everything in it is saved: a member without a
//     connection may hold work the session never got, and a new session could
//     not take it;
//  5. only then does the old key go from the folder's key file.
//
// A page that is closed half-way leaves sessions nobody joins for RekeyHold;
// after that they open as before, with the old folder key, which the key file
// still has: the change is not finished.

const (
	// RekeyAsk is the longest the members are given to save.
	RekeyAsk = 60 * time.Second
	// RekeyHold is how long nobody joins a session that waits for its key.
	RekeyHold = 2 * time.Minute
)

// UnderFolder answers the sessions of the files in and below a folder of a
// storage.
func (r *Relay) UnderFolder(ctx context.Context, storageID int64, folder string) ([]*model.CoEditSession, error) {
	all, err := r.store.ListCoEditSessionsIn(ctx, storageID)
	if err != nil {
		return nil, err
	}
	folder = strings.Trim(folder, "/")
	out := all[:0]
	for _, s := range all {
		if folder == "" || strings.HasPrefix(s.Path, folder+"/") {
			out = append(out, s)
		}
	}
	return out, nil
}

// Unsaved reports whether a session holds changes its file does not.
func Unsaved(s *model.CoEditSession) bool { return s.ChangesHead > s.SavedThrough }

func (r *Relay) hold(ctx context.Context, sid string, until int64) error {
	return r.change(ctx, sid, func(_ context.Context, s *model.CoEditSession) (bool, error) {
		if s.RekeyUntilMs == until {
			return false, nil
		}
		s.RekeyUntilMs = until
		return true, nil
	})
}

// AskToSave tells a session's members to save, until `until`, and lets nobody
// join before then. A member connected to another process hears of it at its
// socket's next sign of life.
func (r *Relay) AskToSave(ctx context.Context, sid string, until time.Time) error {
	if err := r.hold(ctx, sid, until.UnixMilli()); err != nil {
		return err
	}
	r.hub.rekey(sid, until.UnixMilli())
	return nil
}

// CloseForRekey takes everybody out of a session. It answers the session,
// which waits for Reseal, nil when it is gone: its base was never handed over.
func (r *Relay) CloseForRekey(ctx context.Context, sid string) (*model.CoEditSession, error) {
	if err := r.hold(ctx, sid, r.opts.Now().Add(RekeyHold).UnixMilli()); err != nil {
		if errors.Is(err, ErrNoSession) {
			return nil, nil
		}
		return nil, err
	}
	members, err := r.store.ListCoEditMembers(ctx, sid)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if err := r.Leave(ctx, sid, m.Client, "rekeyed"); err != nil && !errors.Is(err, ErrNotMember) {
			return nil, err
		}
	}
	_, err = r.forget(ctx, sid, func(s *model.CoEditSession) bool { return !ready(s) })
	if err != nil && !errors.Is(err, ErrNoSession) {
		return nil, err
	}
	return r.store.GetCoEditSession(ctx, sid)
}

// EndRekey lets people join a session again: the key change is over, or was
// given up before the members were taken out.
func (r *Relay) EndRekey(ctx context.Context, sid string) error { return r.hold(ctx, sid, 0) }

// Reseal is a session key sealed again.
type Reseal struct {
	// Was is the sealed key the caller opened, Sealed the same key sealed with
	// the new folder key.
	Was, Sealed string
	// File and SavedTo: the caller rewrote nothing but the header of the
	// session's file (of the file its saves go to). nil: it did not.
	File, SavedTo *Rewritten
}

// Rewritten is a file before and after its header was rewritten, From as the
// session knows it. To is the server's own reading of the file.
type Rewritten struct {
	// From reports whether a signature is that of the file before.
	From func(sig string) bool
	To   string
}

// Reseal puts a session's key back sealed with another folder key, by
// compare-and-set: ErrKeyChanged when the sealed key is not the one the caller
// opened, or a file is not the version the session holds. ErrBusy while
// somebody is in the session: they hold the old folder key.
func (r *Relay) Reseal(ctx context.Context, sid string, q Reseal) error {
	if q.Was == "" || q.Sealed == "" || len(q.Sealed) > MaxSealedKeyBytes {
		return ErrBadRequest
	}
	return r.change(ctx, sid, func(_ context.Context, s *model.CoEditSession) (bool, error) {
		if s.KeyMode != KeyFolder {
			return false, ErrBadRequest
		}
		if s.Members > 0 {
			return false, ErrBusy
		}
		if s.SealedKey != q.Was {
			return false, ErrKeyChanged
		}
		file := &s.BaseSig
		if s.SavedTo == "" && s.SavedSig != "" {
			file = &s.SavedSig
		}
		for _, f := range []struct {
			new *Rewritten
			sig *string
		}{{q.File, file}, {q.SavedTo, &s.SavedSig}} {
			if f.new == nil {
				continue
			}
			// A session begun after the header was written again has the file
			// as it is already.
			known := *f.sig == f.new.To || f.new.From(*f.sig)
			if f.new.To == "" || (f.sig == &s.SavedSig && s.SavedSig == "") || !known {
				return false, ErrKeyChanged
			}
			*f.sig = f.new.To
		}
		s.SealedKey = q.Sealed
		s.RekeyUntilMs = 0
		return true, nil
	})
}
