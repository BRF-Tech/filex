package sync

import (
	"path"
	"slices"
	"strings"
	gosync "sync"
)

// scanBehind is the set of folders a scan has shown to the explorer before
// their contents: a folder whose row a listing just created and whose own
// listing is still to come, and a folder bigger than one transaction whose
// rows are part-way in (applyListing). The catalogue does not vouch for them,
// so they are listed from the storage (Worker.CatalogueBehind).
//
// It lives in memory: a restart, or a change to the storage's settings, in the
// middle of a pass forgets it until the next pass has listed the folder.
type scanBehind struct {
	mu   gosync.Mutex
	dirs map[string]struct{}
}

func behindKey(dir string) string { return path.Clean("/" + dir) }

func (b *scanBehind) add(dir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.dirs == nil {
		b.dirs = map[string]struct{}{}
	}
	b.dirs[behindKey(dir)] = struct{}{}
}

func (b *scanBehind) remove(dir string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.dirs, behindKey(dir))
}

func (b *scanBehind) has(dir string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.dirs[behindKey(dir)]
	return ok
}

// settle ends a walk of dir: of the folders at or below it only those the walk
// could not list stay in the set, and what is below them. Any other is one it
// does not enter (a link back up the tree), which no later walk would take off.
func (b *scanBehind) settle(dir string, unlisted []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for d := range b.dirs {
		if atOrBelow(d, dir) && !slices.ContainsFunc(unlisted, func(u string) bool { return atOrBelow(d, u) }) {
			delete(b.dirs, d)
		}
	}
}

func atOrBelow(key, dir string) bool {
	top := behindKey(dir)
	return key == top || strings.HasPrefix(key, strings.TrimSuffix(top, "/")+"/")
}

// noteBehind puts dir in the set. Not before the storage's first full scan is
// over (nothing is vouched for until then, and every folder would be in it),
// and not on a lazy storage, which answers folder by folder itself.
//
// ⚠ Called before the rows it is about commit, so no listing sees them first.
func (s *storageSyncer) noteBehind(dir string) {
	if s.lazy.Load() != nil || (s.storage.LastSyncAt == nil && !s.synced.Load()) {
		return
	}
	s.behind.add(dir)
}

// CatalogueBehind reports whether a scan has put dir in the catalogue but not
// all of what dir holds: its listing comes from the storage until it has.
func (w *Worker) CatalogueBehind(storageID int64, dir string) bool {
	if w == nil {
		return false
	}
	s, ok := w.syncer(storageID)
	return ok && s.behind.has(dir)
}
