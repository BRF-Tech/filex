package filelock

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// oneAway is a table that does not answer about storage 2.
type oneAway struct{ db.FileLockStore }

var errAway = errors.New("away")

func (o oneAway) RenewFileLocks(ctx context.Context, storage int64, locks []db.FileLockRenewal, d, lease, now int64) (map[int64]bool, error) {
	if storage == 2 {
		if _, bounded := ctx.Deadline(); !bounded {
			return nil, errors.New("no time limit")
		}
		return nil, errAway
	}
	return o.FileLockStore.RenewFileLocks(ctx, storage, locks, d, lease, now)
}

func holds(t *testing.T, s *Service, storage int64, rel string) *model.FileLock {
	t.Helper()
	token, _, err := s.Take(context.Background(), time.Now().Add(-time.Minute), Want{Place: At(storage, rel), For: Lease, Holder: Holder{UserID: 7}})
	require.NoError(t, err)
	l, err := s.Mine(context.Background(), 7, token)
	require.NoError(t, err)
	return l
}

func leaseOf(t *testing.T, s *Service, l *model.FileLock) int64 {
	t.Helper()
	on, err := s.On(context.Background(), time.Now(), At(l.StorageID, l.Rel))
	require.NoError(t, err)
	require.NotNil(t, on)
	return on.LeaseMs
}

// A storage that fails is an error for those with a lock in it, and for nobody
// else who was renewed in the same round.
func TestRenewSoon_OneStorageFails(t *testing.T) {
	s := New(oneAway{&memory{}})
	type result struct {
		got map[int64]bool
		err error
	}
	ask := func(locks ...*model.FileLock) chan result {
		out := make(chan result, 1)
		go func() {
			got, err := s.RenewSoon(context.Background(), locks)
			out <- result{got, err}
		}()
		return out
	}
	one, two, three := holds(t, s, 1, "a.docx"), holds(t, s, 2, "a.docx"), holds(t, s, 3, "a.docx")
	was := three.LeaseMs
	fine, both := ask(one), ask(two, three)
	r := <-fine
	require.NoError(t, r.err)
	require.True(t, r.got[one.ID])
	r = <-both
	require.ErrorIs(t, r.err, errAway)
	require.Equal(t, map[int64]bool{three.ID: true}, r.got)
	require.Greater(t, leaseOf(t, s, three), was)
}

// Whoever gives up is let go at once, and takes nobody's renewal with them.
func TestRenewSoon_ACancelledRequest(t *testing.T) {
	s := New(&memory{})
	left, stays := holds(t, s, 1, "a.docx"), holds(t, s, 1, "b.docx")
	was := left.LeaseMs
	ctx, cancel := context.WithCancel(context.Background())
	gone := make(chan error, 1)
	go func() {
		_, err := s.RenewSoon(ctx, []*model.FileLock{left})
		gone <- err
	}()
	cancel()
	require.ErrorIs(t, <-gone, context.Canceled)
	left.LeaseMs = 0 // it is the caller's again, also while the round runs
	got, err := s.RenewSoon(context.Background(), []*model.FileLock{stays})
	require.NoError(t, err)
	require.True(t, got[stays.ID])
	require.Greater(t, leaseOf(t, s, left), was, "it was on its way, and is renewed")

	// The next one starts a round of its own.
	time.Sleep(2 * renewGather)
	got, err = s.RenewSoon(context.Background(), []*model.FileLock{stays})
	require.NoError(t, err)
	require.True(t, got[stays.ID])
}
