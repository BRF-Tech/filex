package trash

import (
	"context"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// A grant on something in the trash (task #403: a delete into the trash
// carries the item's grants to its trash key) names an internal path,
// `.filex-trash/<time>-<random>__<name>…`, that nobody typed and nobody can
// open. Every place that shows a grant to a person, an agent or the audit log
// shows it the same way, through Show: at the path the item came from, marked
// in the trash, with the trash entry it is on. Such a grant can only be
// removed (the handlers refuse a new grant or a level change on a path in the
// trash); restoring the item brings it back to work.
//
// GrantPlaces is one listing's worth of that: it remembers the trash rows it
// has read, so a page of grants costs one lookup per entry. Not safe for
// concurrent use.
type GrantPlaces struct {
	store db.Store
	rows  map[grantRow]*model.Node
}

type grantRow struct {
	storageID int64
	rel       string
}

// NewGrantPlaces starts a listing's lookups.
func NewGrantPlaces(store db.Store) *GrantPlaces {
	return &GrantPlaces{store: store, rows: map[grantRow]*model.Node{}}
}

// Show rewrites g, for showing only, when it is on something in the trash:
// PathPrefix becomes the path the item came from, InTrash is set, and
// TrashEntryID names the trash entry (the item's own row, or the deleted
// folder's it was in). Any other grant is left as it is. ⚠ The grant is a
// picture after this: never authorise on it or write it back.
func (p *GrantPlaces) Show(ctx context.Context, g *model.FileGrant) {
	if g == nil || g.InTrash || !IsTrashPath(g.PathPrefix) {
		return
	}
	rel := db.GrantRel(g.PathPrefix)
	if row := p.row(ctx, g.StorageID, rel); row != nil {
		showIn(g, row)
		return
	}
	if entry, ok := entryKey(rel); ok {
		if row := p.row(ctx, g.StorageID, entry); row != nil {
			showIn(g, row)
			return
		}
	}
	// No row says where it came from (purged, or deleted outside filex):
	// the item's name, still in the trash, with nothing to open.
	g.PathPrefix = nameInTrash(rel)
	g.InTrash = true
}

// row answers the trash row at rel, or nil.
func (p *GrantPlaces) row(ctx context.Context, storageID int64, rel string) *model.Node {
	k := grantRow{storageID, rel}
	if n, ok := p.rows[k]; ok {
		return n
	}
	n, err := p.store.GetNodeByPathIncludingDeleted(ctx, storageID, pathkey.Hash(storageID, rel))
	if err != nil || n == nil || n.DeletedAt == nil || !IsTrashPath(n.Path) {
		n = nil
	}
	p.rows[k] = n
	return n
}

// showIn shows g, a grant at or below the trash row n, at the path n came
// from and marked in the trash. A row that records no original path gives
// the name only.
func showIn(g *model.FileGrant, n *model.Node) {
	rel, at := db.GrantRel(g.PathPrefix), db.GrantRel(n.Path)
	below := strings.TrimPrefix(rel, at)
	if orig, known := OriginalPath(n); known {
		g.PathPrefix = db.GrantRel(orig) + below
	} else {
		g.PathPrefix = nameInTrash(rel)
	}
	g.InTrash = true
	g.TrashEntryID = n.ID
}

// entryKey answers the trash entry rel is in (`.filex-trash/<key>`).
func entryKey(rel string) (string, bool) {
	rest, ok := strings.CutPrefix(db.GrantRel(rel), Prefix+"/")
	if !ok || rest == "" {
		return "", false
	}
	key, _, _ := strings.Cut(rest, "/")
	return Prefix + "/" + key, true
}

// nameInTrash is rel without the trash and the key's time and random part:
// `.filex-trash/1700000000-ab12cd__Acme/sub` is `Acme/sub`.
func nameInTrash(rel string) string {
	entry, ok := entryKey(rel)
	if !ok {
		return db.GrantRel(rel)
	}
	key := path.Base(entry)
	if _, name, cut := strings.Cut(key, "__"); cut && name != "" {
		key = name
	}
	return key + strings.TrimPrefix(db.GrantRel(rel), entry)
}
