package versioning

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e/keychange"
	"github.com/brf-tech/filex/backend/internal/keylock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/recovery"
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
	return s.restore(ctx, nodeID, versionID, still, func(ctx context.Context, node *model.Node, livePath string, _ storage.Driver) error {
		return s.keepReplaced(ctx, node, livePath, snapshotCurrent)
	})
}

// RestoreKeeping is Restore for a run that replaces many files at a time
// (internal/rewind): the content it replaces is a version that nothing trims
// until `until`, or the file is not touched (ErrNotKept). The pre-write guard
// is not asked: one that is off, or fails open, lets a write through that kept
// nothing.
//
// again, when it is not zero, says that this run began on the file before and
// did not finish, and when the run began: what is there now may be part of the
// version, and what the file was is a version already.
func (s *Service) RestoreKeeping(ctx context.Context, nodeID, versionID int64, until, again time.Time, still ...writehook.Still) error {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return errors.New("versioning: service not initialised")
	}
	return s.restore(ctx, nodeID, versionID, still, func(ctx context.Context, node *model.Node, livePath string, drv storage.Driver) error {
		return s.keepUntil(ctx, node, livePath, drv, until, again)
	})
}

// keepFn keeps the content a restore is about to replace.
type keepFn func(ctx context.Context, node *model.Node, livePath string, drv storage.Driver) error

func (s *Service) restore(ctx context.Context, nodeID, versionID int64, still []writehook.Still, keep keepFn) error {
	if err := s.restoreHeld(ctx, nodeID, versionID, still, keep); err != nil {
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

func (s *Service) restoreHeld(ctx context.Context, nodeID, versionID int64, still []writehook.Still, keep keepFn) error {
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

	// A version from before the folder was encrypted is readable, and nothing
	// readable is put into such a folder (internal/plaindoor).
	if err := s.encryptedOnly(ctx, drv, node.StorageID, livePath, v.StorageKey); err != nil {
		return err
	}
	// One from before the folder's key was replaced opens with no password.
	if err := keychange.Check(ctx, s.Store, plaindoor.Resolver(s.Resolver), node.StorageID, livePath, v.CreatedAt); err != nil {
		return err
	}

	if err := keep(ctx, node, livePath, drv); err != nil {
		return fmt.Errorf("%w: %w", ErrNotKept, err)
	}
	// Keeping it took as long as the file is large, and what writes on the
	// storage itself waits for no turn.
	for _, holds := range still {
		if err := holds(ctx); err != nil {
			return err
		}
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
	if err := db.RecordWrite(ctx, s.Store, node, v.Size, node.Mime, etag, mtime); err != nil {
		return fmt.Errorf("versioning: update node meta: %w", err)
	}
	return nil
}

// encryptedOnly judges the version at key as a file written at livePath.
func (s *Service) encryptedOnly(ctx context.Context, drv storage.Driver, storageID int64, livePath, key string) error {
	rc, err := drv.Read(ctx, key)
	if err != nil {
		return fmt.Errorf("versioning: read version: %w", err)
	}
	defer rc.Close()
	return plaindoor.Door{Store: s.Store, Resolve: plaindoor.Resolver(s.Resolver)}.Kept(ctx, storageID, livePath, rc)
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

// keepUntil makes the content at livePath a version held until `until`. A
// version of it that is there already is held instead of taken twice.
func (s *Service) keepUntil(ctx context.Context, node *model.Node, livePath string, drv storage.Driver, until, again time.Time) error {
	have, err := s.newestIs(ctx, node, livePath, drv, again)
	if err != nil {
		return err
	}
	if have == nil {
		if have, err = s.snapshot(ctx, node.ID, until); err != nil {
			return err
		}
		if have == nil {
			return errors.New("versioning: there was nothing to keep")
		}
		return nil
	}
	return s.Store.HoldNodeVersion(ctx, have.ID, until.Unix())
}

// KeptSince reports whether v holds what node's row says the file holds. Where
// there are no ETags to tell, it does when it was made after since, zero for
// unknown; the caller knows that the row was not written since.
func KeptSince(v *model.NodeVersion, node *model.Node, since time.Time) bool {
	if v.Size != node.Size || v.Etag != node.Etag {
		return false
	}
	return node.Etag != "" || (!since.IsZero() && v.CreatedAt.UnixMilli() >= since.UnixMilli())
}

// newestIs is the file's newest version if it is what the file holds now, else
// nil. With again it is enough that it is what the catalogue says the file
// holds: the content itself may be half replaced.
func (s *Service) newestIs(ctx context.Context, node *model.Node, livePath string, drv storage.Driver, again time.Time) (*model.NodeVersion, error) {
	all, err := s.Store.ListNodeVersions(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 || !KeptSince(all[0], node, again) {
		return nil, nil
	}
	if again.IsZero() {
		obj, err := drv.Stat(ctx, livePath)
		if err != nil {
			return nil, err
		}
		if obj.Size != node.Size || obj.Etag != node.Etag {
			return nil, nil
		}
	}
	if _, err := drv.Stat(ctx, all[0].StorageKey); errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return all[0], nil
}

// limit is how many versions of a file are kept: versions.keep_n, or
// DefaultRetention where that is 0.
func (s *Service) limit(ctx context.Context) int {
	if keep := s.KeepN(ctx); keep > 0 {
		return keep
	}
	return DefaultRetention
}

// dropOld deletes the rows of the versions neither among the keepN newest nor
// held by the protection period (Beyond), and answers them. One that is being
// restored stays, and so does one from before `from`, when that is given.
func (s *Service) dropOld(ctx context.Context, nodeID int64, keepN int, from time.Time) ([]*model.NodeVersion, error) {
	unlock := s.holds.trims.Lock(nodeKey(nodeID))
	defer unlock()
	held := s.holds.of(nodeID)
	period := recovery.Period(ctx, s.Store)
	if len(held) == 0 && period == 0 && from.IsZero() {
		return s.Store.DeleteOldNodeVersions(ctx, nodeID, keepN)
	}
	all, err := s.Store.ListNodeVersions(ctx, nodeID) // newest first
	if err != nil {
		return nil, err
	}
	var gone []*model.NodeVersion
	for _, v := range Beyond(all, keepN, period, time.Now()) {
		if held[v.ID] || v.CreatedAt.Before(from) {
			continue
		}
		if err := s.Store.DeleteNodeVersion(ctx, v.ID); err != nil {
			return gone, err
		}
		gone = append(gone, v)
	}
	return gone, nil
}
