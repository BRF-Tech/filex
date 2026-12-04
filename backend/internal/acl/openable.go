package acl

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/listorder"
	"github.com/brf-tech/filex/backend/internal/memcache"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// What a person can open of a folder they cannot open whole (GitHub #149).
//
// A listing shows the folders on the way to a grant (CanSee) so a person can
// walk to what they hold; nothing else inside them is shown. A folder's own
// recorded size is the total of everything in it, and its recorded date the
// newest change anywhere in it (sync.RecomputeFolderSizes), the folders they
// were never shown included. So every figure ABOUT such a folder - its size
// and its date in a listing, in a search hit, on a Starred row, and the order
// those put it in - is about the parts of it they hold, and the drive usage
// card asks the same question about the storage root (GET
// /api/files/quota/storages). One answer for all of them: OpenableUnder.

// openableTTL is how long one part's figure is reused before it is recounted:
// the drive usage card's 15 seconds, for the same reason. A folder list is
// asked for on every click, a part's figure is an aggregate over every file
// in it, and the figure moves only when something is written there.
const openableTTL = 15 * time.Second

// openableKey names one part of one storage. The figure is about the files
// there, not about who asks, so everybody who holds the part shares it.
type openableKey struct {
	storage int64
	rel     string
}

// Openable is what OpenableUnder counts for a folder: whether the caller
// holds any part of it, the live files of those parts, their bytes, and the
// newest date among them.
type Openable struct {
	// Held is false when nothing below the path is the caller's (a file
	// starred while they could open it, whose grant was taken away): there
	// is no figure of theirs to show, so a row says no size and no date,
	// rather than 0 for a size that is not 0.
	Held  bool
	Files int64
	Bytes int64
	// Newest is the latest of the dates a listing shows for the parts
	// (listorder.NodeFields: the storage's modification time, for a folder
	// the newest of everything in it, else when filex first saw the row), in
	// milliseconds since the epoch. 0 when no part has a row to date it by:
	// the folder then says no date, never its own.
	Newest int64
}

// errNoStore is OpenableUnder on a resolver with nothing to count with.
var errNoStore = errors.New("acl: no store to count the caller's part of a folder with")

// openableCache is the resolver's cache of part figures, made on first use: a
// Resolver built for one check (wasmplugin's guard, onlyoffice) never pays for
// one.
func (r *Resolver) openableCache() *memcache.Cache[openableKey, Openable] {
	r.openableOnce.Do(func() {
		r.openable = memcache.New[openableKey, Openable](memcache.Options{TTL: openableTTL})
	})
	return r.openable
}

// OpenableUnder answers, for each folder in dirs that set's caller cannot open
// (Effective below viewer: a folder CanSee lists only because it is on the way
// to something they hold), what they CAN open below it: the live files and
// bytes of the ReadableRoots inside it, each counted once, each by
// db.Store.StatsUnder, and the newest of their dates, each read off the
// part's own row. A path that is a file they cannot open holds no part of
// theirs: 0 and no date. "" is the storage root, and so the whole of what they
// hold. The answer is keyed by dirs' entries as given.
//
// A folder the caller can open is not in the answer: its own figures are
// theirs, and so are every folder's when they can open the storage root (an
// administrator, an RBAC-off storage, a grant on the root), which answers nil.
// A folder that holds nothing of theirs answers 0, whatever is in it.
//
// ⚠ The rule is ReadableRoots, nothing else: no second reading of the grants
// here, so a figure can never count what the listing would not show.
//
// Each part's figure is reused for openableTTL by everybody who holds it. An
// error means a part could not be counted; callers then say 0 and that it is
// not the whole answer, never the folder's recorded size and never a smaller
// sum presented as complete.
func (r *Resolver) OpenableUnder(ctx context.Context, set *Set, dirs []string) (map[string]Openable, error) {
	if set == nil || set.user == nil || set.storage == nil || len(dirs) == 0 {
		return nil, nil
	}
	roots, whole := set.ReadableRoots()
	if whole {
		return nil, nil
	}
	under := map[string][]string{}
	for _, d := range dirs {
		rel := CleanRel(d)
		if set.Effective(rel) >= LevelViewer {
			continue
		}
		parts := []string{}
		for _, root := range roots {
			if root.Rel != rel && prefixContains(rel, root.Rel) {
				parts = append(parts, root.Rel)
			}
		}
		under[d] = parts
	}
	if len(under) == 0 {
		return nil, nil
	}
	figures := map[string]Openable{}
	for _, parts := range under {
		for _, rel := range parts {
			if _, done := figures[rel]; done {
				continue
			}
			got, err := r.partFigure(ctx, set.storage.ID, rel)
			if err != nil {
				return nil, err
			}
			figures[rel] = got
		}
	}
	out := make(map[string]Openable, len(under))
	for d, parts := range under {
		sum := Openable{Held: len(parts) > 0}
		for _, rel := range parts {
			sum.Files += figures[rel].Files
			sum.Bytes += figures[rel].Bytes
			sum.Newest = max(sum.Newest, figures[rel].Newest)
		}
		out[d] = sum
	}
	return out, nil
}

// partFigure is one part's figure, from the cache or counted.
func (r *Resolver) partFigure(ctx context.Context, storageID int64, rel string) (Openable, error) {
	if r == nil || r.store == nil {
		return Openable{}, errNoStore
	}
	key := openableKey{storage: storageID, rel: rel}
	cache := r.openableCache()
	if got, ok := cache.Get(key); ok {
		return got, nil
	}
	files, bytes, err := r.store.StatsUnder(ctx, storageID, rel)
	if err != nil {
		return Openable{}, err
	}
	got := Openable{Files: files, Bytes: bytes}
	// The part's date is its own row's: a folder's is already the newest of
	// everything in it, all of which the caller can open. No row (not
	// catalogued yet) dates nothing.
	n, err := r.store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, rel))
	switch {
	case err == nil && n != nil && n.DeletedAt == nil:
		got.Newest = listorder.NodeFields(n).Modified
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return Openable{}, err
	}
	cache.Put(key, got)
	return got, nil
}

// openableState is the Resolver's part of this file, embedded so acl.go's
// struct names it once.
type openableState struct {
	openableOnce sync.Once
	openable     *memcache.Cache[openableKey, Openable]
}
