package filelock

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

const (
	// lookEvery is how often a lock that ran out is looked for, while there
	// is one that can.
	lookEvery = 10 * time.Second
	// lookTries bounds the looks in a row that the table did not answer; the
	// next lock taken starts them again.
	lookTries = 30
)

// news is who is told that the locks on a path changed. A lock that is taken,
// let go of or ended is told at once, by the process that did it; nobody does
// anything when one runs out, so that is looked for.
type news struct {
	mu      sync.Mutex
	told    func(storage int64, rel string, infinite bool)
	every   time.Duration
	looking bool
	// again: a lock was taken while the table was being asked.
	again bool
	last  time.Time
}

// Announce names who is told whenever the lock on a path is taken or over (not
// when it is renewed). Called once, before the service is used.
func (s *Service) Announce(told func(storage int64, rel string, infinite bool)) {
	s.announceEvery(lookEvery, told)
}

func (s *Service) announceEvery(every time.Duration, told func(storage int64, rel string, infinite bool)) {
	s.news.mu.Lock()
	s.news.told, s.news.every = told, every
	s.news.mu.Unlock()
	// Locks an earlier start of the server left behind run out as well.
	s.look()
}

func (s *Service) tell(l *model.FileLock) {
	s.news.mu.Lock()
	told := s.news.told
	s.news.mu.Unlock()
	if told != nil {
		told(l.StorageID, l.Rel, l.Infinite)
		s.look()
	}
}

// look starts looking for locks that run out, unless it is going on. It ends
// when none is live.
func (s *Service) look() {
	n := &s.news
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.told == nil {
		return
	}
	if n.looking {
		n.again = true
		return
	}
	n.looking, n.last = true, time.Now()
	time.AfterFunc(n.every, func() { s.lookNow(0) })
}

func (s *Service) lookNow(failed int) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.news.mu.Lock()
	s.news.again = false
	s.news.mu.Unlock()
	now := time.Now()
	over, live, err := s.store.FileLocksOver(ctx, s.news.last.UnixMilli(), now.UnixMilli())
	if err != nil {
		failed++
		slog.Debug("file locks: looking for the ones that ran out", slog.String("err", err.Error()))
	} else {
		failed, s.news.last = 0, now
	}
	for _, l := range over {
		s.news.told(l.StorageID, l.Rel, l.Infinite)
	}
	s.news.mu.Lock()
	defer s.news.mu.Unlock()
	if s.news.again || (err == nil && live) || (failed > 0 && failed < lookTries) {
		time.AfterFunc(s.news.every, func() { s.lookNow(failed) })
		return
	}
	s.news.looking = false
}
