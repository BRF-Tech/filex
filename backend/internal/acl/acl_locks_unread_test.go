package acl

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// locksStore answers ListAppPluginLocks alone, as database/sql does: a
// context that ended is its error, before anything else.
type locksStore struct {
	db.Store
	err error
}

func (s locksStore) ListAppPluginLocks(ctx context.Context, _ int64) ([]*model.AppPluginLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, s.err
}

// Task #382: a lock read cut short by the caller's own context is not a
// database outage to carry on through. fm.example.com logged "acl: app plugin
// locks unavailable, continuing without them … context canceled" for an
// upload-ticket mint whose client had left, and the mint went on as if
// nothing were locked. An unread lock table now refuses every write that
// would ask it, with the context's reason.
func TestLocks_ALockReadCutShortRefusesTheWrite(t *testing.T) {
	r := &Resolver{store: locksStore{}}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	late, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()

	for name, c := range map[string]struct {
		ctx  context.Context
		want error
	}{"cancelled": {cancelled, context.Canceled}, "out of time": {late, context.DeadlineExceeded}} {
		t.Run(name, func(t *testing.T) {
			set := r.Locks(c.ctx, 7)
			if !errors.Is(set.LocksUnread(), c.want) {
				t.Fatalf("LocksUnread = %v, want %v", set.LocksUnread(), c.want)
			}
			err := writegate.Check(set, 0, writegate.Writes("contracts/nda.pdf"))
			if !errors.Is(err, writegate.ErrLocksUnread) || !errors.Is(err, c.want) {
				t.Fatalf("Check = %v, want ErrLocksUnread and %v", err, c.want)
			}
			// A path that is only named asks no lock: nothing to refuse.
			if err := writegate.Check(set, 0, writegate.Names("contracts/nda.pdf")); err != nil {
				t.Errorf("a named-only target: %v", err)
			}
			// The request's own set says the same (LoadSet).
			ls, err := r.LoadSet(c.ctx, &model.User{ID: 1, Role: model.RoleAdmin}, &model.Storage{ID: 7})
			if err != nil {
				t.Fatalf("LoadSet: %v", err)
			}
			if err := writegate.Check(ls, 0, writegate.Writes("a.txt")); !errors.Is(err, writegate.ErrLocksUnread) {
				t.Errorf("LoadSet's set: Check = %v, want ErrLocksUnread", err)
			}
		})
	}
}

// …while a database that fails on a live request is still carried on
// through, as loadLocks has always done: a transient error must not turn
// into "nobody may touch any file".
func TestLocks_ADatabaseFailureStillCarriesOn(t *testing.T) {
	r := &Resolver{store: locksStore{err: errors.New("database is locked")}}
	set := r.Locks(context.Background(), 7)
	if set.LocksUnread() != nil {
		t.Fatalf("LocksUnread = %v, want nil", set.LocksUnread())
	}
	if err := writegate.Check(set, 0, writegate.Writes("contracts/nda.pdf")); err != nil {
		t.Errorf("Check = %v, want nil", err)
	}
	if (*Set)(nil).LocksUnread() != nil {
		t.Error("a nil Set has read nothing to refuse")
	}
}
