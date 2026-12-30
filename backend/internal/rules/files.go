package rules

import (
	"context"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// Scope is a folder with or without what is below it. NodeID 0 is the top of
// the storage.
type Scope struct {
	StorageID int64
	NodeID    int64
	Path      string
	Deep      bool
}

// Scope is the folder a rule is on.
func (p *Parsed) Scope() Scope {
	return Scope{StorageID: p.StorageID, NodeID: p.FolderNodeID, Path: p.FolderPath, Deep: p.Subfolders}
}

// Files answers up to limit of the files in a folder that fits accepts, and how
// many there are. filex's own files and what is in an encrypted folder are not
// among them. A preview and a schedule both ask here, so a rule does what its
// preview said.
func Files(ctx context.Context, store db.Store, in Scope, limit int, fits func(n *model.Node) bool) ([]*model.Node, int, error) {
	var out []*model.Node
	total := 0
	keep := func(n *model.Node) bool {
		if n.Type == model.NodeTypeFile && n.DeletedAt == nil && !syspath.Hidden(n.Path) && fits(n) {
			if total++; len(out) < limit {
				out = append(out, n)
			}
		}
		return true
	}
	if !in.Deep {
		var parent *int64
		if in.NodeID != 0 {
			parent = &in.NodeID
		}
		rows, err := store.ListNodesByParent(ctx, in.StorageID, parent)
		if err != nil {
			return nil, 0, err
		}
		for _, n := range rows {
			keep(n)
		}
		return out, total, nil
	}
	// The encrypted folders first: whether a file is in one is not to be asked
	// of the database a file at a time.
	var sealed []string
	if err := store.EachFileUnder(ctx, in.StorageID, in.Path, func(n *model.Node) bool {
		if n.Name == e2e.MarkerName {
			sealed = append(sealed, Rel(path.Dir("/"+Rel(n.Path)))+"/")
		}
		return true
	}); err != nil {
		return nil, 0, err
	}
	err := store.EachFileUnder(ctx, in.StorageID, in.Path, func(n *model.Node) bool {
		rel := Rel(n.Path)
		for _, dir := range sealed {
			if dir == "/" || strings.HasPrefix(rel, dir) {
				return true
			}
		}
		return keep(n)
	})
	return out, total, err
}
