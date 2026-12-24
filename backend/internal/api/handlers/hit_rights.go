package handlers

import (
	"context"
	"database/sql"
	"errors"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// hitRights is what the caller may see of a search's hits, by storage: one
// Set per storage the hits are in, each loaded once.
type hitRights map[int64]*acl.Set

func (h hitRights) of(storageID int64) *acl.Set { return h[storageID] }

// sees reports whether the caller may be shown n. A hit in a storage that is
// not there any more (the index can be behind the catalogue) is nobody's.
func (h hitRights) sees(n *model.Node) bool {
	set := h[n.StorageID]
	return set != nil && set.CanSee(n.Path)
}

// loadHitRights loads them for nodes. known are storages the caller of it has
// in hand already.
//
// ⚠ An error means the question was not answered, and a search without that
// answer has no results: it fails.
func loadHitRights(ctx context.Context, store db.Store, res *acl.Resolver, user *model.User, nodes []*model.Node, known ...*model.Storage) (hitRights, error) {
	out := hitRights{}
	for _, n := range nodes {
		if _, done := out[n.StorageID]; done {
			continue
		}
		var st *model.Storage
		for _, k := range known {
			if k != nil && k.ID == n.StorageID {
				st = k
			}
		}
		if st == nil {
			var err error
			st, err = store.GetStorage(ctx, n.StorageID)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && st == nil) {
				out[n.StorageID] = nil
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		set, err := res.LoadSet(ctx, user, st)
		if err != nil {
			return nil, err
		}
		out[n.StorageID] = set
	}
	return out, nil
}
