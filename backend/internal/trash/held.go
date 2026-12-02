package trash

// held.go — the deleted folders the purge keeps (issue #383).
//
// A folder row can be deleted while rows under it are still live. The purge
// never takes such a folder (purgeOne, ErrRowsStillUnder): the parent_id
// cascade would take the live rows with it. Older versions left exactly this
// behind, and nothing ever resolved it:
//
//   - up to 0.47 the storage sync took a folder as gone on the listing alone.
//     On an object store a listing that came back short (a slow or failing
//     backend) "lost" folders whose files a Stat still found: the folder row
//     was soft-deleted where it stood, its files stayed live under it, and the
//     next full pass catalogued the folder again as a NEW row. The files still
//     named the deleted row as their parent, so the explorer, which lists by
//     parent, showed the folder empty;
//   - up to 0.49 the queue's "already missing" branches soft-deleted a folder's
//     row alone.
//
// The purge kept those folders every night and said so as a warning each
// time. What an administrator needs instead is to see them once, with a way
// out, and that is what this file answers: HeldFolders lists them, Reattach
// puts their live rows back where the storage has them. The other way out -
// the folder and what is in it put in the trash - is the ordinary delete,
// which the handler queues after Reattach. Nothing here deletes anything.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// HeldEntry is one deleted folder the purge keeps, as Admin → Trash lists it.
type HeldEntry struct {
	ID          int64  `json:"id"`
	StorageID   int64  `json:"storage_id"`
	StorageName string `json:"storage_name,omitempty"`
	// Path is where the folder was (OriginalPath): the path a grant is written
	// about and the one the storage has the folder's files under.
	Path      string    `json:"path"`
	DeletedAt time.Time `json:"deleted_at"`
	// LiveRows is how many live rows still name it as their parent.
	LiveRows int `json:"live_rows"`
	// InTrash: the folder's own bytes were put in the trash, and Reattach is
	// the ordinary restore. False: it was deleted where it stood (Vanished) -
	// what the older versions above did - and its files are still at Path.
	InTrash bool `json:"in_trash"`
	// ReplacedBy is the live folder row that stands at Path now - what the
	// storage sync catalogued when it found the folder again - or nil.
	ReplacedBy *int64 `json:"replaced_by,omitempty"`
	// ReplacedRows is how many live rows the ReplacedBy folder holds itself:
	// what an ordinary delete of the folder at Path puts in the trash besides
	// LiveRows (the "move to trash" way out says so before it asks).
	ReplacedRows int `json:"replaced_rows,omitempty"`
}

// heldListMax is the most held folders one HeldFolders answer carries.
const heldListMax = 500

// HeldFolders lists the deleted folders the purge keeps, in the storages
// scope reaches (nil: every storage; see narrow), at most limit of them
// (heldListMax when limit is 0 or above it).
func (s *Service) HeldFolders(ctx context.Context, scope []int64, limit int) ([]HeldEntry, error) {
	if s == nil || s.Store == nil {
		return nil, errors.New("trash: service not initialised")
	}
	if limit <= 0 || limit > heldListMax {
		limit = heldListMax
	}
	all, err := s.Store.ListStorages(ctx)
	if err != nil {
		return nil, fmt.Errorf("trash: storages: %w", err)
	}
	out := []HeldEntry{}
	for _, st := range all {
		if st == nil || !reaches(scope, st.ID) {
			continue
		}
		rows, err := s.Store.ListHeldFolders(ctx, st.ID, limit-len(out))
		if err != nil {
			return nil, fmt.Errorf("trash: held folders of storage %d: %w", st.ID, err)
		}
		for _, h := range rows {
			n, err := s.Store.GetNode(ctx, h.ID)
			if err != nil || n == nil || n.DeletedAt == nil {
				continue // brought back or purged since the question
			}
			e := HeldEntry{
				ID:          n.ID,
				StorageID:   st.ID,
				StorageName: st.Name,
				DeletedAt:   *n.DeletedAt,
				LiveRows:    h.LiveRows,
				InTrash:     !Vanished(n),
			}
			e.Path, _ = OriginalPath(n)
			if twin := s.standing(ctx, n); twin != nil {
				id := twin.ID
				e.ReplacedBy = &id
				if own, err := s.Store.ListNodesByParent(ctx, st.ID, &id); err == nil {
					e.ReplacedRows = len(own)
				}
			}
			out = append(out, e)
			if len(out) >= limit {
				return out, nil
			}
		}
	}
	return out, nil
}

// standing returns the live folder row at deleted folder n's original path,
// or nil: what the storage sync catalogued when it found the folder again.
func (s *Service) standing(ctx context.Context, n *model.Node) *model.Node {
	orig, known := OriginalPath(n)
	if !known {
		return nil
	}
	row, err := s.Store.GetNodeByPath(ctx, n.StorageID, pathkey.Hash(n.StorageID, orig))
	if err != nil || row == nil || row.ID == n.ID || row.DeletedAt != nil || row.Type != model.NodeTypeDirectory {
		return nil
	}
	return row
}

// ErrNotHeld is Reattach's refusal of a row that is not a held folder: live,
// not a folder, gone, or with nothing live under it any more. Nothing changed.
var ErrNotHeld = errors.New("trash: nothing live is under this folder")

// ErrFolderNotThere is Reattach's refusal of a folder deleted where it stood
// that the storage does not have any more (its Stat said "not found"), or
// whose parent folder is not in the catalogue. Nothing changed: the storage
// sync drops the rows of files that are gone, and catalogues a parent that is
// there, on its next pass.
var ErrFolderNotThere = errors.New("trash: the storage has no folder at that path")

// ReattachResult says what Reattach did.
type ReattachResult struct {
	// FolderID is the live folder the rows are under now.
	FolderID int64 `json:"folder_id"`
	// Moved counts the live rows given a new parent. Their ids, shares,
	// versions, comments and tags stay: only parent_id changes.
	Moved int `json:"moved"`
	// Skipped counts the live rows left where they were: no live folder holds
	// the folder their path names, or another live row already holds their
	// name there.
	Skipped int `json:"skipped"`
	// Revived: no live folder stood at the path, and the held folder's own row
	// came back (deleted where it stood: its deleted mark cleared, that row
	// alone; in the trash: the ordinary restore).
	Revived bool `json:"revived"`
	// FromTrash: the folder that came back was in the trash (the ordinary
	// restore, which brings its trashed subtree back with it); false when it
	// was deleted where it stood. Only meaningful with Revived.
	FromTrash bool `json:"from_trash,omitempty"`
}

// Reattach puts the live rows under held folder nodeID back where the storage
// has them.
//
//   - A live folder row stands at the folder's path (the sync catalogued the
//     folder again as a new row): each live row moves under the live folder
//     its own path names - only its parent changes.
//   - None does, and the folder was deleted where it stood: when the storage
//     still has the folder (Stat), its row comes back to life where it was.
//   - None does, and its bytes are in the trash: the ordinary Restore, which
//     refuses an occupied path like every restore.
//
// Access does not move with it: grants, app locks and protocol locks are
// written about PATHS, a share link reaches what is below its folder by path,
// and no path changes here. What changes is which folder the explorer, the
// folder sizes and the path lookups (which walk parent_id) find the rows in -
// the folder their path has named all along.
//
// It deletes nothing. The held folder row is left as it is; with nothing
// under it the next purge (or the sync's repair of rows deleted where they
// stood) takes it, a row with no bytes of its own (ownsBytesAt).
//
// The caller holds the storage's row gate (rowgate.HoldCtx), so the storage
// sync does not judge these rows half way.
func (s *Service) Reattach(ctx context.Context, nodeID int64) (ReattachResult, error) {
	var res ReattachResult
	if s == nil || s.Store == nil {
		return res, errors.New("trash: service not initialised")
	}
	n, err := s.Store.GetNode(ctx, nodeID)
	if err != nil || n == nil || n.DeletedAt == nil || n.Type != model.NodeTypeDirectory {
		return res, ErrNotHeld
	}
	kids, err := s.Store.ListNodesByParent(ctx, n.StorageID, &n.ID)
	if err != nil {
		return res, fmt.Errorf("trash: list the rows under folder %d: %w", n.ID, err)
	}
	if len(kids) == 0 {
		return res, ErrNotHeld
	}
	orig, known := OriginalPath(n)
	if !known {
		return res, ErrFolderNotThere
	}
	twin := s.standing(ctx, n)
	if twin == nil {
		if err := s.revive(ctx, n, orig); err != nil {
			return res, err
		}
		res.FolderID, res.Revived, res.FromTrash = n.ID, true, !Vanished(n)
		return res, nil
	}
	res.FolderID = twin.ID
	folders := map[string]*int64{cleanRel(orig): &twin.ID}
	for _, k := range kids {
		dir := cleanRel(path.Dir(cleanRel(k.Path)))
		target, seen := folders[dir]
		if !seen {
			target = s.liveFolderAt(ctx, n.StorageID, dir)
			folders[dir] = target
		}
		if target == nil {
			res.Skipped++
			continue
		}
		if err := s.Store.MoveNode(ctx, k.ID, target, k.Name, k.Path, k.PathHash); err != nil {
			res.Skipped++
			continue
		}
		res.Moved++
	}
	return res, nil
}

// revive brings back held folder n itself, at orig, when no live folder
// stands there.
func (s *Service) revive(ctx context.Context, n *model.Node, orig string) error {
	if !Vanished(n) {
		// Its bytes are in the trash: the ordinary restore moves them back and
		// refuses an occupied path.
		return s.Restore(ctx, n.ID)
	}
	// Deleted where it stood: the folder is whatever the storage has at orig.
	// "I could not check" is not "it is there" (the sync's rule, confirmGone).
	if s.Resolver != nil {
		drv, err := s.Resolver(n.StorageID)
		if err != nil {
			return fmt.Errorf("trash: storage %d: %w", n.StorageID, err)
		}
		if _, err := drv.Stat(ctx, orig); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				return ErrFolderNotThere
			}
			return fmt.Errorf("trash: ask the storage about %s: %w", orig, err)
		}
	}
	var parent *int64
	if dir := cleanRel(path.Dir(cleanRel(orig))); dir != "" {
		parent = s.liveFolderAt(ctx, n.StorageID, dir)
		if parent == nil {
			return ErrFolderNotThere
		}
	}
	// ⚠ The row alone, never RestoreNodeAt: that one revives every deleted
	// row whose path is under the folder's (the trash's subtree), and here
	// those are rows the sync deleted where they stood because their files ARE
	// gone. The live rows under the folder were never deleted; they only need
	// their parent back. The folder's own parent is the live folder its path
	// names, moved while the row is still deleted (no live name can clash).
	if !sameParent(n.ParentID, parent) {
		if err := s.Store.MoveNode(ctx, n.ID, parent, n.Name, n.Path, n.PathHash); err != nil {
			return fmt.Errorf("trash: re-home folder %d: %w", n.ID, err)
		}
	}
	return s.Store.RestoreNode(ctx, n.ID)
}

// sameParent reports whether two parent ids name the same row (nil: the root).
func sameParent(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// liveFolderAt returns the id of the live folder row at storage-relative dir,
// or nil ("" is the storage root, which is no row: nil too).
func (s *Service) liveFolderAt(ctx context.Context, storageID int64, dir string) *int64 {
	if dir == "" {
		return nil
	}
	row, err := s.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, dir))
	if err != nil || row == nil || row.DeletedAt != nil || row.Type != model.NodeTypeDirectory {
		return nil
	}
	id := row.ID
	return &id
}

// cleanRel is p as a storage-relative path without leading or trailing slash
// ("" for the root), whichever spelling the row carries.
func cleanRel(p string) string {
	c := strings.Trim(path.Clean("/"+strings.Trim(p, "/")), "/")
	if c == "." {
		return ""
	}
	return c
}
