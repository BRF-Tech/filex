package filelock

import (
	"context"
	"slices"
	"sync"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// memory is db.FileLockStore without a database.
type memory struct {
	mu   sync.Mutex
	next int64
	rows []*model.FileLock
}

func (m *memory) where(keep func(l *model.FileLock) bool) []*model.FileLock {
	var out []*model.FileLock
	for _, l := range m.rows {
		if keep(l) {
			c := *l
			out = append(out, &c)
		}
	}
	return out
}

func (m *memory) HandFileLock(_ context.Context, id int64, l *model.FileLock, now int64, _ []string) (*model.FileLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = slices.DeleteFunc(m.rows, func(l *model.FileLock) bool { return l.ID == id })
	return m.take(l, now, 0)
}

func (m *memory) TakeFileLock(_ context.Context, l *model.FileLock, now int64, _ []string, maxPerUser int) (*model.FileLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.take(l, now, maxPerUser)
}

func (m *memory) take(l *model.FileLock, now int64, maxPerUser int) (*model.FileLock, error) {
	there := m.where(func(t *model.FileLock) bool {
		return t.StorageID == l.StorageID && isLive(t, now) && model.FileLockInTheWay(t.Rel, t.Infinite, l.Rel, l.Infinite)
	})
	if len(there) > 0 {
		return there[0], nil
	}
	if maxPerUser > 0 && l.HolderUserID != 0 {
		held := m.where(func(t *model.FileLock) bool { return t.HolderUserID == l.HolderUserID && isLive(t, now) })
		if len(held) >= maxPerUser {
			return nil, db.ErrFileLockLimit
		}
	}
	m.next++
	c := *l
	c.ID, c.Rev = m.next, 1
	m.rows = append(m.rows, &c)
	return nil, nil
}

func (m *memory) FileLocksAt(_ context.Context, storageID int64, hashes []string, now int64) ([]*model.FileLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.where(func(l *model.FileLock) bool {
		return l.StorageID == storageID && isLive(l, now) && slices.Contains(hashes, l.PathHash)
	}), nil
}

func (m *memory) FileLocksIn(_ context.Context, storageID, now int64) ([]*model.FileLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.where(func(l *model.FileLock) bool { return l.StorageID == storageID && isLive(l, now) }), nil
}

func (m *memory) FileLocksByTokens(_ context.Context, tokenHashes []string) ([]*model.FileLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.where(func(l *model.FileLock) bool { return slices.Contains(tokenHashes, l.TokenHash) }), nil
}

func (m *memory) FileLocksOver(_ context.Context, after, until int64) ([]*model.FileLock, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	over := m.where(func(l *model.FileLock) bool { return l.LeaseMs > after && l.LeaseMs <= until && l.EndedReason == "" })
	return over, slices.ContainsFunc(m.rows, func(l *model.FileLock) bool { return isLive(l, until) }), nil
}

func isLive(l *model.FileLock, now int64) bool { return l.LeaseMs > now && l.EndedReason == "" }

// live is the stored row of a live lock, nil when it is over.
func (m *memory) live(id, now int64) *model.FileLock {
	i := slices.IndexFunc(m.rows, func(l *model.FileLock) bool { return l.ID == id && isLive(l, now) })
	if i < 0 {
		return nil
	}
	return m.rows[i]
}

func (m *memory) RenewFileLocks(_ context.Context, _ int64, locks []db.FileLockRenewal, durationMs, leaseMs, now int64) (map[int64]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	renewed := map[int64]bool{}
	for _, r := range locks {
		l := m.live(r.Lock.ID, now)
		if l == nil || renewed[l.ID] || slices.ContainsFunc(m.rows, func(t *model.FileLock) bool {
			return t.ID != l.ID && t.StorageID == l.StorageID && isLive(t, now) && model.FileLockInTheWay(t.Rel, t.Infinite, l.Rel, l.Infinite)
		}) {
			continue
		}
		l.Rev++
		l.DurationMs, l.LeaseMs = durationMs, leaseMs
		renewed[l.ID] = true
	}
	return renewed, nil
}

func (m *memory) EndFileLock(_ context.Context, id int64, reason, by string, now int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.live(id, now)
	if l == nil {
		return false, nil
	}
	l.Rev++
	l.LeaseMs, l.EndedReason, l.EndedBy = now, reason, by
	return true, nil
}

func (m *memory) DeleteFileLock(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = slices.DeleteFunc(m.rows, func(l *model.FileLock) bool { return l.ID == id })
	return nil
}

func (m *memory) PruneFileLocks(_ context.Context, before int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = slices.DeleteFunc(m.rows, func(l *model.FileLock) bool { return l.LeaseMs < before })
	return nil
}
