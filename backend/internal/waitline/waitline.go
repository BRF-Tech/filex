// Package waitline lets a limited number of attempts be judged at the same
// time, and has the others wait their turn.
//
// A limit on wrong attempts that is asked before a secret is compared and
// counted after it does not hold for attempts that arrive together: each is
// let in before the first is counted. Here an attempt takes a SLOT under the
// same lock its limit is decided under, and keeps it until it has been
// answered, so the limit can count what is still being compared.
//
// An attempt there is no slot for is not refused: people behind one address,
// or the connections of one client, sign in at the same moment with the right
// password. It waits, in the order of arrival, for a bounded time and in a
// line of bounded length.
//
// The sign-in limit (internal/loginguard) and the PIN gate of a public link
// (internal/share) both stand on it.
package waitline

import (
	"context"
	"sync"
	"time"
)

// The bounds of a Line that sets none.
const (
	// DefaultMaxWait is how long an attempt waits for its turn.
	DefaultMaxWait = 10 * time.Second
	// DefaultPerKey is how many may wait for one key.
	DefaultPerKey = 128
	// DefaultTotal is how many may wait in all.
	DefaultTotal = 1024
	// maxHold is how long a slot is believed. Every slot is given back when
	// its attempt ends; one that never ends (a provider that hangs) must not
	// shut its account out for ever.
	maxHold = 5 * time.Minute
)

// Decision is a Judge's answer.
type Decision int

const (
	// Wait: not now; ask again when a slot is given back.
	Wait Decision = iota
	// Admit gives the attempt its slot.
	Admit
	// Refuse ends the wait without one.
	Refuse
)

// Judge decides about one attempt. held answers how many slots a key has out.
// It runs under the owner's lock and must neither block nor take it.
type Judge[K comparable] func(held func(K) int) Decision

// Result is how Enter ended.
type Result int

const (
	// Admitted: the attempt has its slot and may be judged.
	Admitted Result = iota
	// Refused by the Judge.
	Refused
	// Busy: its turn did not come in time, the line is full, or the caller
	// went away. Nothing was decided about the attempt.
	Busy
)

// Line is the slots in use and the attempts waiting. The zero value is ready.
// Everything in it is guarded by the lock its owner passes to Enter, which
// must be the same one each time.
type Line[K comparable] struct {
	// MaxWait, PerKey and Total replace the defaults when they are set. Set
	// them before the first Enter.
	MaxWait time.Duration
	PerKey  int
	Total   int

	held    map[K]int
	open    map[*Slot[K]]struct{}
	waiting []*waiter[K]
}

// Slot is one attempt being judged. Every method is safe on a nil Slot and
// after Release.
type Slot[K comparable] struct {
	line  *Line[K]
	mu    *sync.Mutex
	keys  []K
	since time.Time
	held  bool
}

type waiter[K comparable] struct {
	slot   *Slot[K]
	judge  Judge[K]
	done   chan struct{} // closed when decided
	result Result
	over   bool
}

// Enter asks judge about an attempt that counts against keys, and waits while
// the answer is Wait. An Admitted attempt must Release its slot however it
// ends; the slot is nil for every other result.
//
// known (nil: nobody) is asked, outside the lock, about an attempt that would
// have to wait: true lets it go on with no slot. ⚠ It is only for a secret
// that is not being guessed. An answer that depends on whether the secret is
// RIGHT for something guessable would be a comparison the limit never sees.
func (l *Line[K]) Enter(ctx context.Context, mu *sync.Mutex, keys []K, judge Judge[K], known func() bool) (*Slot[K], Result) {
	w := &waiter[K]{slot: &Slot[K]{line: l, mu: mu, keys: keys}, judge: judge, done: make(chan struct{})}
	mu.Lock()
	l.waiting = append(l.waiting, w)
	l.pump()
	if !w.over {
		l.dropStale(time.Now().Add(-maxHold))
	}
	if w.over {
		mu.Unlock()
		return w.answer()
	}
	maxWait := l.maxWait()
	full := l.full(w)
	if full {
		l.leave(w)
	}
	mu.Unlock()

	if known != nil && known() {
		mu.Lock()
		if !w.over {
			l.leave(w)
			w.slot, w.result = &Slot[K]{}, Admitted
		}
		mu.Unlock()
		return w.answer()
	}
	if full {
		return nil, Busy
	}

	t := time.NewTimer(maxWait)
	defer t.Stop()
	select {
	case <-w.done:
		return w.answer()
	case <-t.C:
	case <-ctx.Done():
	}
	// The turn may have come at the same moment.
	mu.Lock()
	if !w.over {
		l.leave(w)
		w.result = Busy
	} else if w.result == Admitted && ctx.Err() != nil {
		w.slot.ReleaseLocked()
		w.result = Busy
	}
	mu.Unlock()
	return w.answer()
}

func (w *waiter[K]) answer() (*Slot[K], Result) {
	if w.result != Admitted {
		return nil, w.result
	}
	return w.slot, Admitted
}

// Release gives the slot back; the next in line gets its turn. Only the first
// call does anything.
func (s *Slot[K]) Release() {
	if s == nil || s.mu == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ReleaseLocked()
}

// ReleaseLocked is Release for a caller that holds the owner's lock: what it
// changed there before counts for the next in line.
func (s *Slot[K]) ReleaseLocked() {
	if s == nil || !s.held {
		return
	}
	s.line.free(s)
	s.line.pump()
}

// Held is how many slots k has out, for the owner's lock holder.
func (l *Line[K]) Held(k K) int { return l.held[k] }

// Open is how many slots are out, for the owner's lock holder.
func (l *Line[K]) Open() int { return len(l.open) }

// Waiting is how many attempts wait, for the owner's lock holder.
func (l *Line[K]) Waiting() int { return len(l.waiting) }

func (l *Line[K]) maxWait() time.Duration {
	if l.MaxWait > 0 {
		return l.MaxWait
	}
	return DefaultMaxWait
}

// pump asks about everybody waiting, first come first. One who cannot go on
// yet does not hold up the others: they may be waiting for another key.
func (l *Line[K]) pump() {
	keep := l.waiting[:0]
	for _, w := range l.waiting {
		switch w.judge(l.Held) {
		case Admit:
			l.take(w.slot)
			w.result = Admitted
		case Refuse:
			w.result = Refused
		default:
			keep = append(keep, w)
			continue
		}
		w.over = true
		close(w.done)
	}
	clear(l.waiting[len(keep):])
	l.waiting = keep
}

func (l *Line[K]) take(s *Slot[K]) {
	if l.held == nil {
		l.held, l.open = map[K]int{}, map[*Slot[K]]struct{}{}
	}
	s.held, s.since = true, time.Now()
	l.open[s] = struct{}{}
	for _, k := range s.keys {
		l.held[k]++
	}
}

func (l *Line[K]) free(s *Slot[K]) {
	s.held = false
	delete(l.open, s)
	for _, k := range s.keys {
		if l.held[k]--; l.held[k] <= 0 {
			delete(l.held, k)
		}
	}
}

// dropStale takes back the slots given out before the time given.
func (l *Line[K]) dropStale(before time.Time) {
	found := false
	for s := range l.open {
		if s.since.Before(before) {
			l.free(s)
			found = true
		}
	}
	if found {
		l.pump()
	}
}

// full: w stands in a line that was at its length already.
func (l *Line[K]) full(w *waiter[K]) bool {
	total, perKey := l.Total, l.PerKey
	if total <= 0 {
		total = DefaultTotal
	}
	if perKey <= 0 {
		perKey = DefaultPerKey
	}
	if len(l.waiting) > total {
		return true
	}
	for _, k := range w.slot.keys {
		n := 0
		for _, o := range l.waiting {
			for _, ok := range o.slot.keys {
				if ok == k {
					n++
					break
				}
			}
		}
		if n > perKey {
			return true
		}
	}
	return false
}

func (l *Line[K]) leave(w *waiter[K]) {
	for i, o := range l.waiting {
		if o == w {
			l.waiting = append(l.waiting[:i], l.waiting[i+1:]...)
			return
		}
	}
}
