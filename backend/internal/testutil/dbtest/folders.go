package dbtest

import (
	"context"
	"path"
	"strings"
	"sync/atomic"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// CatalogueFolderMaker makes a folder in the catalogue only, each folder of
// its path once, and answers its node id: the maker of an account's own
// folder (auth.HomeFolderMaker, task #400) for a test whose storage has
// nothing on disk. made, when not nil, counts the calls.
func CatalogueFolderMaker(store db.Store, made *atomic.Int64) func(ctx context.Context, storageID int64, rel string) (int64, error) {
	return func(ctx context.Context, storageID int64, rel string) (int64, error) {
		if made != nil {
			made.Add(1)
		}
		var parent *int64
		built := ""
		var id int64
		for _, seg := range strings.Split(strings.Trim(rel, "/"), "/") {
			built = path.Join(built, seg)
			p := "/" + built
			hash := pathkey.Hash(storageID, p)
			if n, _ := store.GetNodeByPath(ctx, storageID, hash); n != nil {
				id = n.ID
				parent = &id
				continue
			}
			n, err := store.CreateNode(ctx, &model.Node{
				StorageID: storageID, ParentID: parent, Name: seg, Path: p, PathHash: hash,
				StorageKey: p, Type: model.NodeTypeDirectory, SyncState: model.SyncStateSynced,
			})
			if err != nil {
				return 0, err
			}
			id = n.ID
			parent = &id
		}
		return id, nil
	}
}
