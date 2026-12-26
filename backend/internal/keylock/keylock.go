// Package keylock serialises work per key: one holder of a key at a time,
// any number of keys at once. A key's lock lives while it is held or waited
// for, and is dropped afterwards, so a map of names does not grow with every
// name ever locked.
package keylock

import (
	"context"
	"sync"
)

// Map is a set of locks by key. The zero value is ready to use.
type Map struct {
	mu    sync.Mutex
	locks map[string]*entry
}

type entry struct {
	held chan struct{} // holds one value while the key is held
	refs int
}

// Lock waits until key is free, takes it, and answers the function that
// gives it back (call it exactly once).
func (m *Map) Lock(key string) (unlock func()) {
	unlock, _ = m.LockCtx(context.Background(), key)
	return unlock
}

// LockCtx is Lock for a caller that waits no longer than ctx lives. When ctx
// ends first, its error is the answer and nothing is held (unlock is nil).
func (m *Map) LockCtx(ctx context.Context, key string) (unlock func(), err error) {
	m.mu.Lock()
	if m.locks == nil {
		m.locks = map[string]*entry{}
	}
	e := m.locks[key]
	if e == nil {
		e = &entry{held: make(chan struct{}, 1)}
		m.locks[key] = e
	}
	e.refs++
	m.mu.Unlock()
	leave := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		e.refs--
		if e.refs == 0 {
			delete(m.locks, key)
		}
	}
	select {
	case e.held <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-e.held
			leave()
		})
	}, nil
}

// Len is the number of keys held or waited for (tests).
func (m *Map) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.locks)
}
