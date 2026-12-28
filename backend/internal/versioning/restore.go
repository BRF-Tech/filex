package versioning

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/keylock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Restoring a version.
//
// ⚠ A restore keeps the content it replaces, as every write does, and keeping
// one trims the history to its limit (Snapshot, Cleanup). With the history
// full that trimmed the oldest version - and when the oldest was the one being
// restored, its row and its bytes were deleted a moment before they were
// needed: the answer was a 500 and the version was gone. With one version kept
// (versions.keep_n = 1) that was every restore. So:
//
//   - the version is held from before anything else happens until the restore
//     is over, and no trim of this process takes a held one: not this
//     restore's, not that of a save or of another restore at the same moment.
//     ⚠ Of this process: the holds are in memory, so with several filex
//     servers on one database another one's trim can still take it. That
//     restore fails, before the live file is touched or in the middle of the
//     copy, and the version is gone;
//   - what cannot be restored is refused before anything is changed: a version
//     that does not exist, is another file's, or has no bytes left;
//   - the history is trimmed once more after the restore, when nothing is held
//     any more, so the limit holds. A restore that failed leaves the version
//     where it was, one over the limit until the next trim.
//
// Restores of one file run one after the other (in one process, again), so
// each keeps what the one before it left.
//
// From the copy on, a restore runs to its end whether or not its caller still
// waits (storage.DetachMutation): stopped between the copy and the row, the
// file is the version's and the catalogue describes what it replaced.

// ErrVersionNotFound is Restore's answer for a version that is not this
// file's, or whose content the storage no longer has. Nothing was changed.
var ErrVersionNotFound = errors.New("versioning: version not found")

// ErrNotKept is Restore's answer when the content about to be replaced could
// not be kept. Nothing was changed.
var ErrNotKept = errors.New("versioning: the current content could not be kept")

// holds is which versions this process is restoring, and what it does with a
// file's history one at a time. In memory: another filex server on the same
// database sees none of it. The zero value is ready.
type holds struct {
	// restores is one restore of a file at a time, trims one trim (or one new
	// hold) of a file at a time: a hold is either there before a trim picks
	// what goes, or taken after the rows are gone, and then the version is
	// found missing before anything is changed.
	// takes is one version of a file being taken at a time (record.go). It is
	// taken inside restores and outside trims, never the other way round.
	restores, takes, trims keylock.Map

	mu sync.Mutex
	n  map[int64]map[int64]int // file → version → restores that need it
}

func (h *holds) take(nodeID, versionID int64) (release func()) {
	unlock := h.trims.Lock(nodeKey(nodeID))
	defer unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n == nil {
		h.n = map[int64]map[int64]int{}
	}
	if h.n[nodeID] == nil {
		h.n[nodeID] = map[int64]int{}
	}
	h.n[nodeID][versionID]++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.n[nodeID][versionID]--; h.n[nodeID][versionID] == 0 {
			delete(h.n[nodeID], versionID)
		}
		if len(h.n[nodeID]) == 0 {
			delete(h.n, nodeID)
		}
	}
}

// of is the held versions of a file.
func (h *holds) of(nodeID int64) map[int64]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[int64]bool, len(h.n[nodeID]))
	for id := range h.n[nodeID] {
		out[id] = true
	}
	return out
}

func nodeKey(id int64) string { return strconv.FormatInt(id, 10) }

// Restore copies a recorded version back over the live path.
//
// The content it replaces is kept first: by the pre-write guard
// (writehook.BeforeOverwrite) where that is on, and otherwise when
// snapshotCurrent asks for it. A guard that fails open keeps it when it can;
// snapshotCurrent takes its place, and a version that was asked for and cannot
// be taken refuses the restore. Never by both: that would record the same bytes
// twice and spend a place in the history on the copy.
//
// still are the caller's conditions for replacing what is there, asked in the
// file's turn, as writehook.Overwrite asks a write's.
func (s *Service) Restore(ctx context.Context, nodeID, versionID int64, snapshotCurrent bool, still ...writehook.Still) error {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return errors.New("versioning: service not initialised")
	}
	if err := s.restoreHeld(ctx, nodeID, versionID, snapshotCurrent, still); err != nil {
		return err
	}
	ctx, cancel := storage.DetachMutation(ctx)
	defer cancel()
	if _, err := s.Cleanup(ctx, nodeID, s.limit(ctx)); err != nil {
		slog.Warn("versioning: the history was not trimmed after a restore",
			slog.Int64("node", nodeID), slog.String("err", err.Error()))
	}
	return nil
}

func (s *Service) restoreHeld(ctx context.Context, nodeID, versionID int64, snapshotCurrent bool, still []writehook.Still) error {
	release := s.holds.take(nodeID, versionID)
	defer release()
	unlock := s.holds.restores.Lock(nodeKey(nodeID))
	defer unlock()

	v, err := s.Store.GetNodeVersion(ctx, versionID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (v == nil || v.NodeID != nodeID)) {
		return ErrVersionNotFound
	}
	if err != nil {
		return fmt.Errorf("versioning: get version: %w", err)
	}
	// No other write between the version and the content that replaces it.
	node, livePath, done, err := s.turnOf(ctx, nodeID)
	if err != nil {
		return err
	}
	defer done()
	for _, holds := range still {
		if err := holds(ctx); err != nil {
			return err
		}
	}
	drv, err := s.Resolver(node.StorageID)
	if err != nil {
		return fmt.Errorf("versioning: resolve storage: %w", err)
	}
	if _, err := drv.Stat(ctx, v.StorageKey); errors.Is(err, storage.ErrNotFound) {
		slog.Warn("versioning: a version has no content in the storage",
			slog.Int64("node", nodeID), slog.Int64("version", versionID), slog.String("key", v.StorageKey))
		return ErrVersionNotFound
	} else if err != nil {
		return fmt.Errorf("versioning: stat version: %w", err)
	}

	if err := s.keepReplaced(ctx, node, livePath, snapshotCurrent); err != nil {
		return fmt.Errorf("%w: %w", ErrNotKept, err)
	}

	// The last moment to leave with nothing changed.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("versioning: %w", err)
	}
	ctx, cancel := storage.DetachMutation(ctx)
	defer cancel()
	if err := s.copyOrStream(ctx, drv, node.StorageID, v.StorageKey, livePath); err != nil {
		return fmt.Errorf("versioning: restore copy: %w", err)
	}

	// Update node row's size/etag from the restored version so subsequent
	// reads/quotas line up.
	etag, mtime := v.Etag, node.DBMtime
	if obj, err := drv.Stat(ctx, livePath); err == nil && obj.Size == v.Size {
		etag, mtime = obj.Etag, obj.Mtime
		ctx = db.WithNodeDigest(ctx, v.SHA256)
	}
	if err := s.Store.UpdateNodeMeta(ctx, nodeID, v.Size, node.Mime, etag, mtime); err != nil {
		return fmt.Errorf("versioning: update node meta: %w", err)
	}
	return nil
}

// turnOf waits for the file's turn (writehook.Turn) and answers the file as it
// is then: whoever had the turn before may have moved it, and a restore to
// where it was would bring back a file nobody has there any more.
func (s *Service) turnOf(ctx context.Context, nodeID int64) (node *model.Node, livePath string, done func(), err error) {
	read := func() (*model.Node, string, error) {
		n, err := s.Store.GetNode(ctx, nodeID)
		if err != nil {
			return nil, "", fmt.Errorf("versioning: get node: %w", err)
		}
		at := n.Path
		if n.StorageKey != "" {
			at = n.StorageKey
		}
		if at == "" {
			return nil, "", errors.New("versioning: node has no live path")
		}
		return n, at, nil
	}
	if node, livePath, err = read(); err != nil {
		return nil, "", nil, err
	}
	for range turnTries {
		done, err = writehook.Turn(ctx, node.StorageID, livePath)
		if err != nil {
			return nil, "", nil, fmt.Errorf("%w: %w", ErrNotKept, err)
		}
		now, at, err := read()
		if err != nil {
			done()
			return nil, "", nil, err
		}
		if now.StorageID == node.StorageID && at == livePath {
			return now, at, done, nil
		}
		done()
		node, livePath = now, at
	}
	return nil, "", nil, fmt.Errorf("%w: the file kept moving", ErrNotKept)
}

// turnTries bounds how often a restore follows a file that moves.
const turnTries = 5

// keepReplaced takes the version of the content a restore is about to
// replace. KeepingEmpty: a restore is asked for by hand, so what it replaces
// is kept even when it is a file emptied a moment ago.
func (s *Service) keepReplaced(ctx context.Context, node *model.Node, livePath string, snapshotCurrent bool) error {
	if snapshotCurrent && !writehook.OverwriteGuarded() {
		_, err := s.Snapshot(ctx, node.ID)
		return err
	}
	return writehook.BeforeOverwrite(KeepingEmpty(ctx), node.StorageID, livePath)
}

// limit is how many versions of a file are kept: versions.keep_n, or
// DefaultRetention where that is 0.
func (s *Service) limit(ctx context.Context) int {
	if keep := s.KeepN(ctx); keep > 0 {
		return keep
	}
	return DefaultRetention
}

// dropOld deletes the rows of the versions beyond the keepN newest, and
// answers them. One that is being restored stays.
func (s *Service) dropOld(ctx context.Context, nodeID int64, keepN int) ([]*model.NodeVersion, error) {
	unlock := s.holds.trims.Lock(nodeKey(nodeID))
	defer unlock()
	held := s.holds.of(nodeID)
	if len(held) == 0 {
		return s.Store.DeleteOldNodeVersions(ctx, nodeID, keepN)
	}
	all, err := s.Store.ListNodeVersions(ctx, nodeID) // newest first
	if err != nil {
		return nil, err
	}
	var gone []*model.NodeVersion
	for i, v := range all {
		if i < keepN || held[v.ID] {
			continue
		}
		if err := s.Store.DeleteNodeVersion(ctx, v.ID); err != nil {
			return gone, err
		}
		gone = append(gone, v)
	}
	return gone, nil
}
