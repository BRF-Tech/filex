package filelock

import (
	"context"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

const (
	// renewGather is how long a renewal waits for others to go with it.
	renewGather = 200 * time.Millisecond
	// renewFor bounds one storage's part of a round, renewRound all of it: a
	// client waits ten seconds for its answer, and one storage whose row
	// somebody holds must not cost the others theirs.
	renewFor   = 5 * time.Second
	renewRound = 20 * time.Second
)

// renewals is what waits to be renewed (RenewSoon).
type renewals struct {
	mu      sync.Mutex
	waiting []*renewal
	running bool
}

type renewal struct {
	locks []*model.FileLock
	done  chan struct{}
	got   map[int64]bool
	err   error
}

// RenewSoon renews locks for Lease, together with what others ask for in the
// same moment: one transaction for each storage, one storage after the other.
//
// ⚠ It is the one write that every open document costs every minute, also when
// nobody does anything. Each on its own they would come by the hundred a
// second in a large office, all wait for the storage's row (db.FileLockSQL),
// and on SQLite hold up every other write of the server. Here they never have
// more than one connection, and when the database is slow more of them go
// together instead of queueing up.
func (s *Service) RenewSoon(ctx context.Context, locks []*model.FileLock) (map[int64]bool, error) {
	if len(locks) == 0 {
		return nil, nil
	}
	// Copies: whoever stops waiting has their own back at once.
	r := &renewal{done: make(chan struct{})}
	for _, l := range locks {
		c := *l
		r.locks = append(r.locks, &c)
	}
	q := &s.renewals
	q.mu.Lock()
	q.waiting = append(q.waiting, r)
	if !q.running {
		q.running = true
		go s.renewWaiting()
	}
	q.mu.Unlock()
	select {
	case <-r.done:
		return r.got, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// renewWaiting renews what waits, until nothing does.
func (s *Service) renewWaiting() {
	q := &s.renewals
	for {
		time.Sleep(renewGather)
		q.mu.Lock()
		round := q.waiting
		q.waiting = nil
		if len(round) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()

		var all []*model.FileLock
		for _, r := range round {
			all = append(all, r.locks...)
		}
		ctx, cancel := context.WithTimeout(context.Background(), renewRound)
		now := time.Now()
		renewed, err := s.RenewMany(ctx, now, all, Lease)
		cancel()
		for _, r := range round {
			r.got = map[int64]bool{}
			for _, l := range r.locks {
				if renewed[l.ID] {
					r.got[l.ID] = true
				} else if err != nil {
					r.err = err // not known: its storage may be the one that failed
				}
			}
			close(r.done)
		}
	}
}
