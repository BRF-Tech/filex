package coedit

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
)

// The document lock of an editing session (#630; internal/filelock). While
// somebody who may change the file is in its session, the session holds the
// one lock every other program asks before it opens the file for editing: a
// mounted drive or WebDAV then says who has it, and opens it for reading.
//
//   - One lock for the whole session, in the name of one of its writers; when
//     that person leaves and another writer stays, it goes over to them.
//   - It is a lease: each writer's socket keeps it (HoldLock, every
//     coeditTouchEvery). It goes with the last writer; when every process that
//     served the session is gone, it runs out.
//   - A lock another program had first stays that program's: Hello.LockedBy.
//     The session takes it over when it ends.
//   - An administrator who ends the session's lock lets another program in
//     that is quick enough; while the session goes on it takes the lock again.
//
// Without a lock table (FILEX_FILE_LOCKS=0), or when it does not answer, a
// session goes on without a lock, as before.

// AttachLocks gives the relay the table of who is editing what.
func (r *Relay) AttachLocks(s *filelock.Service) { r.locks.Store(s) }

// LockedBy is the lock another program holds on a file, nil when there is
// none, or it is an editing session's.
func (r *Relay) LockedBy(ctx context.Context, storageID int64, path string) *model.FileLock {
	locks := r.locks.Load()
	if locks == nil {
		return nil
	}
	at := filelock.At(storageID, path)
	l, err := locks.On(ctx, time.Now(), at)
	if err != nil {
		slog.Warn("coedit: cannot read who has a file", slog.String("err", err.Error()))
		return nil
	}
	if l == nil || sessionLock(l, at) {
		return nil
	}
	return l
}

// sessionLock reports whether l is an editing session's lock on the file at:
// a file has one session.
func sessionLock(l *model.FileLock, at filelock.Place) bool {
	return l.Client == filelock.ClientCoEdit && l.Rel == at.Rel
}

// HoldLock brings a session's lock in line with who is in it: taken, renewed,
// given over to a writer who is still there, or let go of when none is. It
// answers another program's lock on the file, nil when there is none.
func (r *Relay) HoldLock(ctx context.Context, sid string) *model.FileLock {
	locks := r.locks.Load()
	if locks == nil {
		return nil
	}
	// Twice at the most: somebody may join while the last writer's lock goes.
	for range 2 {
		other, again, err := r.holdLock(ctx, locks, sid)
		if err != nil {
			if !errors.Is(err, filelock.ErrLimit) && !errors.Is(err, filelock.ErrPathTooLong) {
				slog.Warn("coedit: a session goes on without its file lock", slog.String("sid", sid), slog.String("err", err.Error()))
			}
			return nil
		}
		if !again {
			return other
		}
	}
	return nil
}

func (r *Relay) holdLock(ctx context.Context, locks *filelock.Service, sid string) (other *model.FileLock, again bool, err error) {
	s, err := r.store.GetCoEditSession(ctx, sid)
	if err != nil || s == nil || !atHome(s) {
		return nil, false, err
	}
	writers, err := r.writers(ctx, sid)
	if err != nil {
		return nil, false, err
	}
	now := time.Now()
	at := filelock.At(s.StorageID, s.Path)
	l, err := locks.On(ctx, now, at)
	if err != nil {
		return nil, false, err
	}
	if l != nil && !sessionLock(l, at) {
		return l, false, nil
	}
	if len(writers) == 0 {
		if l == nil {
			return nil, false, nil
		}
		if err := locks.Release(ctx, l); err != nil {
			return nil, false, err
		}
		writers, err = r.writers(ctx, sid)
		return nil, len(writers) > 0, err
	}
	want := filelock.Want{Place: at, For: filelock.Lease, Holder: filelock.Holder{
		UserID: writers[0].UserID, Name: writers[0].Name, Client: filelock.ClientCoEdit, Device: sid,
	}}
	switch {
	case l == nil:
		_, _, err = locks.Take(ctx, now, want)
	case !holds(l, writers):
		_, err = locks.Hand(ctx, now, l, want)
	case l.LeaseMs-now.UnixMilli() < (filelock.Lease - filelock.RenewEvery).Milliseconds():
		_, err = locks.RenewSoon(ctx, []*model.FileLock{l})
	}
	var locked *filelock.LockedError
	if errors.As(err, &locked) {
		if sessionLock(locked.Lock, at) {
			return nil, false, nil
		}
		return locked.Lock, false, nil
	}
	return nil, false, err
}

func (r *Relay) writers(ctx context.Context, sid string) ([]*model.CoEditMember, error) {
	ms, err := r.store.ListCoEditMembers(ctx, sid)
	if err != nil {
		return nil, err
	}
	out := ms[:0]
	for _, m := range ms {
		if m.CanEdit {
			out = append(out, m)
		}
	}
	return out, nil
}

func holds(l *model.FileLock, writers []*model.CoEditMember) bool {
	for _, m := range writers {
		if m.UserID == l.HolderUserID && m.Name == l.HolderName {
			return true
		}
	}
	return false
}

// moveLock takes a session's lock along when its file was renamed.
func (r *Relay) moveLock(ctx context.Context, fromStorage int64, from string, s *model.CoEditSession) {
	locks := r.locks.Load()
	if locks == nil {
		return
	}
	at, to := filelock.At(fromStorage, from), filelock.At(s.StorageID, s.Path)
	l, err := locks.On(ctx, time.Now(), at)
	if err == nil && l != nil && sessionLock(l, at) && l.Device == s.SID {
		if at.Storage == to.Storage {
			_, err = locks.Hand(ctx, time.Now(), l, filelock.Want{Place: to, For: filelock.Lease, Holder: filelock.Holder{
				UserID: l.HolderUserID, Name: l.HolderName, Client: l.Client, Device: l.Device,
			}})
		} else {
			err = locks.Release(ctx, l)
		}
	}
	if err != nil && !errors.Is(err, filelock.ErrLocked) {
		slog.Warn("coedit: a session's file lock did not follow its file", slog.String("sid", s.SID), slog.String("err", err.Error()))
	}
	r.HoldLock(ctx, s.SID)
}
