// Package trash implements retention-based purging of soft-deleted nodes.
//
// Nodes carry a `deleted_at` timestamp; a daily goroutine in server.Start
// calls PurgeExpired to hard-delete + remove the underlying storage object
// for nodes whose deleted_at is older than the configured retention window
// (settings key "trash.retention_days", default 30).
package trash

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2e/keychange"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// SettingKey is the settings table row that stores the retention days value.
const SettingKey = "trash.retention_days"

// Prefix is the in-storage directory soft-deleted objects are renamed into.
// It is syspath.Trash — the one list of filex's own directories, through
// which every listing filters it out — and Restore renames back out of it.
const Prefix = syspath.Trash

// NewKey returns a fresh storage-relative trash key for base:
// `.filex-trash/<unix>-<rand>__<base>` — the exact shape vfDelete mints, so
// every surface (manager, AI, DAV) lands deletions in the same trash layout.
func NewKey(base string) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s/%d-%s__%s", Prefix, time.Now().Unix(), hex.EncodeToString(b[:]), base)
}

// DefaultRetentionDays is used when the setting is missing or unparseable.
const DefaultRetentionDays = 30

// StorageResolver maps storage_id → live driver. Same shape used elsewhere.
type StorageResolver func(int64) (storage.Driver, error)

// OnPurge is called once per node the instant before its row is destroyed for
// good, so the caches keyed on that node id can release their bytes.
//
// It exists because a purge is the ONE moment at which "this node will never
// come back" is true — a soft delete is reversible, and a cache dropped there
// would be a cache dropped for a file the user can restore. Wiring it as a
// callback keeps this package free of the thumbnail pipeline and the upload
// staging area, which both live above it.
//
// Best-effort: an implementation must not fail the purge.
type OnPurge func(ctx context.Context, nodeID int64)

// OnGrantGone writes one grant the trash removed to the audit log (task #403):
// a purged entry's (reason `purged`), or one a restored item's grant replaced
// where it landed (reason `replaced_by_restored_grant`). A purged one comes
// as shown (GrantPlaces.Show: the path it was given on, InTrash). meta is
// the reason (and where a restore landed); the implementation adds who and
// what, and names the person the work is done for. protocolsync.TrashGrantsGone is the one
// implementation, the same that writes the grants of an item deleted without
// the trash; it lives above this package, which it imports.
//
// The grants move and go whether or not it is wired: only the log line is
// missing without it. Best-effort: an implementation must not fail the purge
// or the restore.
type OnGrantGone func(ctx context.Context, g *model.FileGrant, meta map[string]any)

// Service is the retention engine entry point.
type Service struct {
	Store    db.Store
	Resolver StorageResolver
	Quota    *quota.Service
	// Reclaim, when wired, releases the per-node caches (the cached thumbnail
	// JPEG, any staging directory still holding this node's bytes). See
	// OnPurge. Nil is a no-op, which is what the unit tests use.
	Reclaim OnPurge
	// GrantsGone, when wired (internal/server), writes the grants a purge or
	// a restore removed to the audit log (OnGrantGone). Nil logs them only.
	GrantsGone OnGrantGone
	// DeletesSince, when wired (ops.Service.DeletesSince), answers when the
	// oldest delete still waiting or running on a storage was asked for: what
	// it puts in the trash has no row yet and is no stray (strays.go).
	DeletesSince func(ctx context.Context, storageID int64) (since time.Time, waiting bool, err error)

	// sweep admits one purge sweep at a time (see sweepLock): the nightly
	// retention run, EmptyOlderThan and every RunEmpty take it.
	sweep sweepLock
}

// New constructs a Service.
func New(store db.Store, resolver StorageResolver, q *quota.Service) *Service {
	return &Service{Store: store, Resolver: resolver, Quota: q}
}

// RetentionDays reads the configured retention window in days.
func (s *Service) RetentionDays(ctx context.Context) int {
	if s == nil || s.Store == nil {
		return DefaultRetentionDays
	}
	v, err := s.Store.GetSetting(ctx, SettingKey)
	if err != nil || v == "" {
		return DefaultRetentionDays
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return DefaultRetentionDays
	}
	return n
}

// PurgeResult is returned by PurgeExpired / EmptyOlderThan to summarise a run.
type PurgeResult struct {
	Scanned int   `json:"scanned"`
	Deleted int   `json:"deleted"`
	Failed  int   `json:"failed"`
	Bytes   int64 `json:"bytes"`
	// Held counts the folders the run kept because live rows still name them
	// as their parent (ErrRowsStillUnder). They are counted in Failed too -
	// they were not purged - but they are not an error of the run: Admin →
	// Trash lists them with what to do about each (HeldFolders, issue #383).
	Held int `json:"held"`
}

// PurgeExpired hard-deletes nodes whose deleted_at is older than the
// configured retention window, or than the protection period when that is
// longer (KeepDays).
//
// It waits its turn behind a running "empty the trash" rather than sweeping
// the same rows beside it (see sweepLock).
func (s *Service) PurgeExpired(ctx context.Context) (PurgeResult, error) {
	if s == nil || s.Store == nil {
		return PurgeResult{}, errors.New("trash: service not initialised")
	}
	if err := s.sweep.acquire(ctx); err != nil {
		return PurgeResult{}, err
	}
	defer s.sweep.release()
	days := s.KeepDays(ctx)
	// UTC: SQLite compares deleted_at (CURRENT_TIMESTAMP, UTC) with the bound
	// parameter as TEXT, so a local-zone bound was off by the zone's offset.
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	// nil = every storage: the nightly retention sweep is not narrowed.
	return s.purgeOlderThan(ctx, cutoff, nil, nil)
}

// EmptyOlderThan ignores the configured retention and purges anything older
// than the supplied days value (admin "empty trash now" operation). Pass 0
// for olderThanDays to wipe every soft-deleted node the protection period does
// not hold any more.
//
// storageID limits the purge to one storage; 0 means every storage the caller
// can reach.
//
// ⚠⚠ The parameter exists because it was MISSING while the UI claimed it was
// there. `POST /api/admin/trash/empty` decoded `storage_id` into a struct
// field nothing read, and the confirmation dialog said "If you picked a
// storage, only that one is affected." An admin who narrowed the operation to
// one storage and confirmed it permanently destroyed the trash of EVERY
// storage — irreversibly, with the dialog telling them the opposite.
//
// It is RunEmpty in the caller's goroutine, scoped by the caller's context,
// and it ends with that context. The admin endpoint does not use it for that
// reason: a large trash outlives any request, so the endpoint queues the same
// job on the ops queue (ops.SubmitTrashEmpty) and the run belongs to the
// server.
func (s *Service) EmptyOlderThan(ctx context.Context, olderThanDays int, storageID int64) (PurgeResult, error) {
	return s.RunEmpty(ctx, EmptyJob{
		Before:    EmptyCutoff(time.Now(), olderThanDays),
		StorageID: storageID,
		Reach:     Reach(ctx),
	}, nil, nil)
}

// EmptyCutoff is the deleted_at bound an "empty the trash" asked for at `at`
// purges below: `at` itself for 0 days (everything that was in the trash when
// it was asked for — and nothing deleted after), `at` minus the days
// otherwise. UTC, for SQLite's TEXT comparison (see PurgeExpired).
func EmptyCutoff(at time.Time, olderThanDays int) time.Time {
	if olderThanDays < 0 {
		olderThanDays = 0
	}
	return at.UTC().Add(-time.Duration(olderThanDays) * 24 * time.Hour)
}

// ConflictError reports that a restore's original path is occupied. Nothing
// was moved and nothing was un-trashed. It unwraps to os.ErrExist, the same
// error a rename collision maps to 409 with.
type ConflictError struct {
	// Path is the occupied storage-relative path.
	Path string
}

func (e *ConflictError) Error() string { return fmt.Sprintf("trash: %q already exists", e.Path) }

func (e *ConflictError) Unwrap() error { return os.ErrExist }

// occupied reports whether something other than n already holds rel, and both
// halves matter: the BYTES, which the restore's rename would replace (a file)
// or merge into (a folder), and a LIVE row, which the live-only unique index on
// (storage_id, path_hash) (migration 00032) would refuse a second of — after
// the bytes had already left the trash key.
//
// ⚠ A row soft-deleted WHERE IT STOOD (the tombstone pass never retags) has
// its own bytes at rel, if it has any. Those are not an occupant, so the byte
// half is skipped for it; only a live row can take the name from under it.
func (s *Service) occupied(ctx context.Context, drv storage.Driver, n *model.Node, rel string) bool {
	hash := pathkey.Hash(n.StorageID, rel)
	if row, err := s.Store.GetNodeByPath(ctx, n.StorageID, hash); err == nil && row != nil {
		return true
	}
	if drv == nil || pathkey.Hash(n.StorageID, n.Path) == hash {
		return false
	}
	return storage.Exists(ctx, drv, rel)
}

// RestoreFence answers the prefixes a restore of nodeID on storageID fences
// instead of holding the storage's row gate (rowgate.HoldCtx): the entry's
// trash key and its original path, when the entry is a folder on a storage
// that brings a folder back one object at a time (TakeBack's per-object walk
// on an object store, storage.FenceFor) - minutes or hours for a large one,
// during which the storage's whole scan would otherwise wait. nil for a file,
// a storage with real folders, a legacy or vanished entry, or anything it
// cannot read: the restore then holds the gate as before. It reads one row and
// asks no storage (the row says whether the entry is a folder).
func (s *Service) RestoreFence(ctx context.Context, storageID, nodeID int64) []string {
	if s == nil || s.Store == nil || s.Resolver == nil {
		return nil
	}
	n, err := s.Store.GetNode(ctx, nodeID)
	if err != nil || n == nil || n.StorageID != storageID || n.DeletedAt == nil || n.StorageKey == "" || Vanished(n) {
		return nil
	}
	drv, err := s.Resolver(storageID)
	if err != nil {
		return nil
	}
	return storage.FenceFor(drv, n.Type == model.NodeTypeDirectory, n.Path, n.StorageKey)
}

// RestorePlace answers where a restore of nodeID on storageID puts the entry,
// "" for one that stays where it is, is not in the trash or cannot be read.
// The caller holds that name from before Restore asks whether it is free
// (writehook.Onto).
func (s *Service) RestorePlace(ctx context.Context, storageID, nodeID int64) string {
	if s == nil || s.Store == nil {
		return ""
	}
	n, err := s.Store.GetNode(ctx, nodeID)
	if err != nil || n == nil || n.StorageID != storageID || n.DeletedAt == nil || Vanished(n) {
		return ""
	}
	place, _ := OriginalPath(n)
	return place
}

// Restore lifts the deleted_at flag on a node AND moves the underlying
// file back from the `.filex-trash/` location to its original path
// (saved in `storage_key` at delete time).
//
// `path` and `path_hash` flip back to the original; `parent_id` is
// re-resolved from the original path's parent dir so the listing
// re-attaches the row in the right tree.
func (s *Service) Restore(ctx context.Context, nodeID int64) error {
	if s == nil || s.Store == nil {
		return errors.New("trash: service not initialised")
	}
	n, err := s.Store.GetNode(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("trash: get node: %w", err)
	}
	if n.DeletedAt == nil {
		return nil // already live
	}
	// A row deleted where it stood has nothing in the trash to bring back
	// (Vanished): restoring it only made a live row for a file that is not
	// there, which the next sync put back where it came from (issue #74).
	if Vanished(n) {
		return ErrNotInTrash
	}
	origPath := n.StorageKey
	if origPath == "" {
		// Pre-rename row (legacy) — just clear the flag and leave
		// storage layout untouched.
		return s.Store.RestoreNode(ctx, nodeID)
	}
	var drv storage.Driver
	if s.Resolver != nil {
		if drv, err = s.Resolver(n.StorageID); err != nil {
			return fmt.Errorf("trash: storage %d: %w", n.StorageID, err)
		}
	}
	origPath = storage.AsMade(ctx, drv, origPath)
	key, own := s.keyOf(ctx, drv, n)
	if !own {
		return ErrNotInTrash
	}
	// ⚠ Before ANY byte moves, and as an error rather than a log line. The
	// driver step below is a rename: it silently replaces a file at the
	// original path, and for a folder the rename fails with ENOTEMPTY and
	// TakeBack's per-object walk pours the trashed tree INTO the occupying
	// folder, overwriting what shares a name.
	if s.occupied(ctx, drv, n, origPath) {
		return &ConflictError{Path: origPath}
	}
	if err := s.stillOpens(ctx, drv, n, key, origPath); err != nil {
		return err
	}
	// ⚠⚠ The bytes first, and the row only after them: a row brought back over
	// bytes that stayed in the trash is a file nobody can open, and nobody can
	// find the bytes. The one error the row still comes back on is "nothing is
	// under the trash key" (storage.Gone): there is nothing left to wait for.
	if drv != nil {
		// TakeBack mirrors Put: native rename when the driver has one,
		// Copy+Delete when it does not, and a per-object walk for a folder
		// an object store never had a real object for.
		//
		// ⚠ That one is logged, with the key: it is the only record of a
		// restore that delivered nothing.
		if err := TakeBack(ctx, drv, key, origPath); err != nil {
			if !storage.Gone(err) {
				return fmt.Errorf("trash: restore %d: %w", n.ID, err)
			}
			slog.Warn("trash restore move failed",
				slog.Int64("node_id", n.ID),
				slog.String("from", key),
				slog.String("to", origPath),
				slog.String("err", err.Error()))
		}
	}
	parent, err := s.Store.LookupParentByPath(ctx, n.StorageID, origPath)
	if err != nil {
		// Fall back to a root restore — better than leaving the row
		// orphaned in trash forever.
		parent = nil
	}
	if err := s.Store.RestoreNodeAt(ctx, nodeID, parent, origPath); err != nil {
		return err
	}
	s.grantsBack(ctx, n, origPath)
	s.appStateBack(ctx, n, origPath)
	return nil
}

// stillOpens refuses to bring back into an end-to-end encrypted folder what was
// deleted before its key was replaced (keychange.ErrReplaced): no password opens
// it there. A readable file is not this rule's business, and neither is an
// encrypted folder as a whole, which comes back with its own key file.
func (s *Service) stillOpens(ctx context.Context, drv storage.Driver, n *model.Node, key, origPath string) error {
	if drv == nil || n.DeletedAt == nil {
		return nil
	}
	err := keychange.Check(ctx, s.Store, plaindoor.Resolver(s.Resolver), n.StorageID, origPath, s.trashedAt(ctx, n))
	if !errors.Is(err, keychange.ErrReplaced) || n.Type == model.NodeTypeDirectory {
		return err
	}
	rc, rerr := drv.Read(ctx, key)
	if storage.Gone(rerr) {
		return nil // no bytes to judge; Restore says so itself
	}
	if rerr != nil {
		return fmt.Errorf("trash: read %d: %w", n.ID, rerr)
	}
	head, rc, rerr := plaindoor.PeekHead(rc)
	defer rc.Close()
	if rerr != nil {
		return fmt.Errorf("trash: read %d: %w", n.ID, rerr)
	}
	if !e2e.HasEncryptedPrefix(head) {
		return nil
	}
	return err
}

// trashedAt is when n went to the trash: by the journal, in milliseconds, where
// it has a line of its own. deleted_at counts whole seconds, and a key file
// written earlier in that second would look like one written after.
func (s *Service) trashedAt(ctx context.Context, n *model.Node) time.Time {
	at := *n.DeletedAt
	_ = s.Store.EachChangeOf(ctx, []int64{n.ID}, at.Add(-time.Second).UnixMilli(), math.MaxInt64, func(c *model.FileChange) error {
		if c.Kind == model.ChangeTrash {
			at = time.UnixMilli(c.AtMs)
		}
		return nil
	})
	return at
}

// Place is where Restore puts n: where it came from, under the name its storage
// can hold (storage.AsMade). Whoever judges a restore judges this path too.
func (s *Service) Place(ctx context.Context, n *model.Node) string {
	orig, _ := OriginalPath(n)
	if s == nil || s.Resolver == nil || n == nil {
		return orig
	}
	drv, err := s.Resolver(n.StorageID)
	if err != nil {
		return orig
	}
	return storage.AsMade(ctx, drv, orig)
}

// keyOf is n's trash key as drv holds it. own is false when drv holds another
// entry's bytes there and none of n's: a folder that went to the trash with an
// item in it catalogued twice, under the name filex gave it and the disk's own.
func (s *Service) keyOf(ctx context.Context, drv storage.Driver, n *model.Node) (key string, own bool) {
	key = storage.AsMade(ctx, drv, n.Path)
	if key == n.Path {
		return key, true
	}
	other, err := s.Store.GetNodeByPathIncludingDeleted(ctx, n.StorageID, pathkey.Hash(n.StorageID, key))
	return key, err != nil || other == nil || other.ID == n.ID
}

// kept reports whether a delete that failed with err left bytes that are still
// there under a name the storage does not take: the row must stay, it is all
// that names them.
func kept(err error) bool {
	return errors.Is(err, storage.ErrNotFound) && !storage.Gone(err)
}

// appStateBack brings the apps' per-file records the item took into the trash
// back to dest, the path it came back to (task #425; the delete carried them
// to its trash key, db.Store.AppStateIntoTrash). n is the row as it was in the
// trash. Best effort, like grantsBack: the item is back, and a failure leaves
// its records on its trash key, where its purge removes them.
func (s *Service) appStateBack(ctx context.Context, n *model.Node, dest string) {
	if !IsTrashPath(n.Path) || IsTrashPath(dest) {
		return
	}
	if _, err := s.Store.MoveAppPluginState(ctx, n.StorageID, n.Path, n.StorageID, dest); err != nil {
		slog.Warn("trash restore: the apps' records did not come back with the item",
			slog.Int64("node_id", n.ID), slog.String("from", n.Path), slog.String("to", dest),
			slog.String("err", err.Error()))
	}
}

// grantsBack brings the access the item took into the trash back to dest,
// the path it came back to (task #403; db.Store.RestoreFileGrants): its own
// grants, and on an item restored out of a folder still in the trash, the
// folder's access given on the item itself. A grant a restored one replaced
// where it landed is written to the audit log. n is the row as it was in the
// trash. Best effort: the item is back, and a failure leaves its grants on
// its trash key, where an administrator finds them.
func (s *Service) grantsBack(ctx context.Context, n *model.Node, dest string) {
	if !IsTrashPath(n.Path) {
		return
	}
	res, err := s.Store.RestoreFileGrants(ctx, n.StorageID, n.Path, dest, n.Type == model.NodeTypeDirectory)
	if err != nil {
		slog.Warn("trash restore: the grants did not come back with the item",
			slog.Int64("node_id", n.ID), slog.String("from", n.Path), slog.String("to", dest),
			slog.String("err", err.Error()))
		return
	}
	for _, g := range res.Replaced {
		s.grantGone(ctx, g, map[string]any{
			"reason": "replaced_by_restored_grant",
			"to":     db.GrantRel(dest),
		})
	}
}

// grantGone writes one grant the trash removed to the audit log (GrantsGone),
// or to the log when that is not wired.
func (s *Service) grantGone(ctx context.Context, g *model.FileGrant, meta map[string]any) {
	if s.GrantsGone != nil {
		s.GrantsGone(ctx, g, meta)
		return
	}
	slog.Info("trash: a grant went", slog.Int64("grant", g.ID), slog.String("path", g.PathPrefix),
		slog.Any("reason", meta["reason"]))
}

// OriginalPath resolves the path a trashed row is JUDGED on: where the file
// came from, which is the only path a grant, a confinement root or a restore
// is ever written about. `known` is false when the row does not record one.
//
// `storage_key` holds it — SoftDeleteAndRetag writes it there while rewriting
// `path` to the trash key. When the column is EMPTY (legacy rows; migration
// 00033 deliberately left those alone) the row's own `path` is the original,
// because nothing renamed it: the sync tombstone pass's SoftDeleteNode leaves
// `path` exactly where the file lived.
//
// ⚠ The one shape with no answer is a resolved path that is ITSELF inside
// `.filex-trash/` — the walk used to mint rows for the trash's own bytes, and
// the tombstone pass soft-deleted them where they stood (see
// sync.reconcileTrash). A trash key records the basename and nothing else, so
// the folder the file came from is not recoverable from the row by anyone.
// Every caller that authorises on the result must DENY when known is false:
// the alternative asks about `.filex-trash/…`, a path no rule is written
// about, and hands the answer to whoever holds a grant on the bin. The path is
// still returned, for display.
func OriginalPath(n *model.Node) (orig string, known bool) {
	if n == nil {
		return "", false
	}
	orig = n.StorageKey
	if orig == "" {
		orig = n.Path
	}
	return orig, orig != "" && !IsTrashPath(orig)
}

// List returns soft-deleted entries (the trash listing for the admin UI).
//
// Each entry's `Path` is the ORIGINAL path (`storage_key`) so the user
// sees where the item lived, not the internal `.filex-trash/...` key.
// `TTLDays` is the days remaining before automatic purge.
func (s *Service) List(ctx context.Context, storageID *int64, limit, offset int) ([]TrashEntry, int, error) {
	if s == nil || s.Store == nil {
		return nil, 0, errors.New("trash: service not initialised")
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, total, err := s.Store.ListTrashed(ctx, storageID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	retention := s.KeepDays(ctx)
	now := time.Now()
	storageNames := map[int64]string{}
	if all, err := s.Store.ListStorages(ctx); err == nil {
		for _, st := range all {
			storageNames[st.ID] = st.Name
		}
	}
	deleters := s.deleterNames(ctx, rows)
	out := make([]TrashEntry, 0, len(rows))
	for _, n := range rows {
		entry := TrashEntry{
			ID:        n.ID,
			StorageID: n.StorageID,
			Name:      n.Name,
			Size:      n.Size,
			Mime:      n.Mime,
		}
		entry.StorageName = storageNames[n.StorageID]
		if n.DeletedBy != nil {
			by := *n.DeletedBy
			entry.DeletedByID = &by
			entry.DeletedByName = deleters[by]
		}
		// The ORIGINAL path (OriginalPath's rule, legacy fallback included),
		// and the ORIGINAL basename rather than the `<unix>-<rand>__name` key
		// the node was renamed to on soft-delete. A row that records no
		// original path keeps its trash key here — see OriginalPath for why
		// the handler must not authorise on it.
		entry.Path, _ = OriginalPath(n)
		entry.At = n.Path
		entry.Vanished = Vanished(n)
		if n.StorageKey != "" {
			entry.Name = path.Base(n.StorageKey)
		}
		if n.DeletedAt != nil {
			entry.DeletedAt = *n.DeletedAt
			elapsed := now.Sub(*n.DeletedAt) / (24 * time.Hour)
			remaining := retention - int(elapsed)
			if remaining < 0 {
				remaining = 0
			}
			entry.TTLDays = &remaining
		}
		out = append(out, entry)
	}
	return out, total, nil
}

// deleterNames resolves the accounts that trashed `rows` to display names,
// in one lookup for the page — the file listing's owner column does the same.
// A failed lookup is not fatal: the ids are still true, and a client shows an
// id it has no name for the way it shows an owner it has no name for.
func (s *Service) deleterNames(ctx context.Context, rows []*model.Node) map[int64]string {
	seen := map[int64]bool{}
	ids := make([]int64, 0, 4)
	for _, n := range rows {
		if n.DeletedBy == nil || *n.DeletedBy <= 0 || seen[*n.DeletedBy] {
			continue
		}
		seen[*n.DeletedBy] = true
		ids = append(ids, *n.DeletedBy)
	}
	if len(ids) == 0 {
		return nil
	}
	names, err := s.Store.GetUserDisplayNames(ctx, ids)
	if err != nil {
		slog.Warn("trash: resolve who deleted", slog.String("err", err.Error()))
		return nil
	}
	return names
}

// ErrNotInTrash is PurgeOne's refusal of a row that is not in the trash (any
// more): nothing was deleted.
var ErrNotInTrash = errors.New("trash: the item is not in the trash")

// PurgeOne immediately hard-deletes a single trashed node (admin / owner).
//
// ⚠⚠ Only while it IS trashed — read here, at the moment of the purge, not
// when the purge was asked for. A purge queued from the Trash page (ops.OpPurge)
// can wait behind other jobs, and an entry restored in the meantime is a live
// folder again: purging it hard-deleted its rows and everything that cascades
// from them (shares, tags, comments, versions), dropped its thumbnails and
// released its quota — the live bytes stayed, invisible to every listing. A
// row that is live answers ErrNotInTrash and nothing happens to it.
func (s *Service) PurgeOne(ctx context.Context, nodeID int64) error {
	if s == nil || s.Store == nil {
		return errors.New("trash: service not initialised")
	}
	n, err := s.Store.GetNode(ctx, nodeID)
	if err != nil {
		return err
	}
	if n.DeletedAt == nil {
		return ErrNotInTrash
	}
	return s.purgeOne(ctx, n)
}

// TrashEntry is the projection returned by List — flat shape the admin
// UI consumes directly.
type TrashEntry struct {
	ID          int64     `json:"id"`
	StorageID   int64     `json:"storage_id"`
	StorageName string    `json:"storage_name,omitempty"`
	Path        string    `json:"path"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	Mime        string    `json:"mime,omitempty"`
	DeletedAt   time.Time `json:"deleted_at"`
	TTLDays     *int      `json:"ttl_days,omitempty"`
	// Who put it in the trash (migration 00061), in the shape the file
	// listing gives an owner: the account id, its display name, and — set by
	// the handler, which knows who is asking — whether that was the asker.
	// All three are absent when nobody in filex is named on the row: the
	// scanner found the object gone, the virus scan quarantined it, or it was
	// trashed before filex kept this. The client decides what to call that.
	DeletedByID   *int64 `json:"deleted_by_id,omitempty"`
	DeletedByName string `json:"deleted_by_name,omitempty"`
	DeletedBySelf bool   `json:"deleted_by_self,omitempty"`
	// Draft is set by the handler on a discarded draft of the asker's own
	// (issue #71): it came from their Drafts, not from a folder, and Path is
	// then just its name — the drafts area is never named to a client.
	Draft bool `json:"draft,omitempty"`
	// E2eRoot is the end-to-end encrypted folder the item was deleted from
	// (a wire path), set by the handler; absent otherwise.
	E2eRoot string `json:"e2e_root,omitempty"`
	// At is where the entry is in the trash (`.filex-trash/<key>…`, the row's
	// path): its grants are there (task #403), and acl.Set.ForTrashed judges
	// it by them. Never sent.
	At string `json:"-"`
	// Vanished: the row was deleted where it stood and nothing of it is in the
	// trash (see Vanished). Not a trash entry: the listing leaves it out and a
	// restore refuses it. Never sent — a client is never shown one.
	Vanished bool `json:"-"`
}

// RunDailyLoop ticks PurgeExpired every interval until ctx is cancelled.
// First tick happens after `interval`, not immediately, so a flapping server
// doesn't hammer the backend on restart.
func (s *Service) RunDailyLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			res, err := s.PurgeExpired(ctx)
			if err != nil {
				slog.Warn("trash purge run failed", slog.String("err", err.Error()))
				continue
			}
			if res.Deleted > 0 || res.Failed > 0 {
				slog.Info("trash purge complete",
					slog.Int("scanned", res.Scanned),
					slog.Int("deleted", res.Deleted),
					slog.Int("failed", res.Failed),
					slog.Int("held", res.Held),
					slog.Int64("bytes", res.Bytes))
			}
		}
	}
}

// purgeOlderThan does the heavy lifting shared by PurgeExpired and EmptyOlderThan.
//
// For each node found:
//  1. resolve storage driver (best effort — swallow lookup errors);
//  2. delete backing object via Deleter;
//  3. decrement owner quota;
//  4. hard-delete the row.
//
// ⚠⚠ It walks the trash with a cursor. It used to ask for "the oldest batch"
// on every pass and rely on the purge to empty the window — but a row it
// skipped (another storage, another tenant) or failed to purge stayed in the
// window, and once a full batch of those sat at the head every pass was the
// same batch: nothing purged, no end. A tenant emptying their own trash on an
// instance where any other tenant had 500 older deleted files spun until the
// proxy gave up; the nightly worker, which has no deadline, would never have
// stopped.
//
// scope is the set of storages it may touch (narrow): nil every storage, an
// empty slice none. progress, when set, is told the running totals after every
// row it purged or failed to purge (the ops row's progress).
func (s *Service) purgeOlderThan(ctx context.Context, cutoff time.Time, scope []int64, progress func(PurgeResult)) (PurgeResult, error) {
	if s == nil || s.Store == nil {
		return PurgeResult{}, errors.New("trash: service not initialised")
	}
	if scope != nil && len(scope) == 0 {
		return PurgeResult{}, nil // a scope that reaches no storage purges nothing
	}
	const batchSize = 500
	var res PurgeResult
	var after int64
	// ⚠⚠ A held folder is said once per run, at INFO, never once per folder
	// at WARN (issue #383). It is not a failure anybody can fix by retrying:
	// the same folders were kept every night, and each one was a WARN with an
	// `err`, which the error tracker takes as an event - nine events a day on
	// one install, for two months, about a state the run reports correctly.
	// The state itself is shown where an administrator can act on it (Admin →
	// Trash, HeldFolders).
	var held []int64
	defer func() {
		if res.Held > 0 {
			slog.Info("trash purge: kept folders that live rows are still under; Admin → Trash lists them",
				slog.Int("held", res.Held),
				slog.Any("node_ids", held))
		}
	}()
	for {
		// Narrowed in the SQL as well as by reaches() below, so rows of
		// storages the run may not touch are never even read — and walked by
		// id, so a row passed over or failed is never read twice.
		batch, err := s.Store.ListTrashedExpired(ctx, cutoff, scope, after, batchSize)
		if err != nil {
			return res, fmt.Errorf("trash: list: %w", err)
		}
		if len(batch) == 0 {
			return res, nil
		}
		for _, n := range batch {
			after = max(after, n.ID)
			// A run that was cut short stops HERE, and says so. Carrying on
			// through the batch failed every remaining row on the dead context
			// — each one logged and counted as a failed purge — and then the
			// run returned nil, as if it had finished.
			if err := ctx.Err(); err != nil {
				return res, err
			}
			if !reaches(scope, n.StorageID) {
				continue
			}
			res.Scanned++
			// ⚠ A row that has started finishes, on a context the run's
			// cancellation does not reach. A row is several steps — the
			// storage delete, the caches, the database row — and a
			// cancellation landing between them left a row in the trash whose
			// bytes were already gone: listed, "restorable", and nothing to
			// restore. Cancelling stops the run at the next row (above).
			if err := s.purgeOne(context.WithoutCancel(ctx), n); err != nil {
				res.Failed++
				if errors.Is(err, ErrRowsStillUnder) {
					res.Held++
					if len(held) < heldLogMax {
						held = append(held, n.ID)
					}
				} else {
					slog.Warn("trash purge one failed",
						slog.Int64("node_id", n.ID),
						slog.String("err", err.Error()))
				}
			} else {
				res.Deleted++
				res.Bytes += n.Size
			}
			if progress != nil {
				progress(res)
			}
		}
		if len(batch) < batchSize {
			return res, nil
		}
	}
}

// purgeOne deletes the storage object (best effort), decrements quota, and
// hard-deletes the DB row.
//
// Directories first purge their trashed descendants explicitly: the nodes
// table cascades parent_id on hard delete, so removing the folder row first
// would silently drop the child rows BEFORE their storage objects and quota
// were reclaimed (leaked `.filex-trash/` objects).
func (s *Service) purgeOne(ctx context.Context, n *model.Node) error {
	var drv storage.Driver
	if s.Resolver != nil {
		drv, _ = s.Resolver(n.StorageID)
	}
	key, own := n.Path, true
	if drv != nil && ownsBytesAt(n.Path) {
		key, own = s.keyOf(ctx, drv, n)
	}
	if n.Type == model.NodeTypeDirectory {
		s.purgeDirDescendants(ctx, n, own)
		// ⚠⚠ Issue #104: a LIVE row that still names the folder as its parent
		// would go with it (the parent_id cascade) - a row nobody deleted,
		// gone from every listing, its quota never released, its caches and
		// history left behind. The shape is real on older databases: the
		// queue's "already missing" branches soft-deleted a folder where it
		// stood and left its contents live under it. Such a folder stays until
		// nothing live is bound to it (the storage sync drops those rows once
		// it finds their files gone); the purge never takes a live row.
		if live, err := s.Store.ListNodesByParent(ctx, n.StorageID, &n.ID); err != nil {
			return fmt.Errorf("trash: list the rows under folder %d: %w", n.ID, err)
		} else if len(live) > 0 {
			return fmt.Errorf("%w: folder %d (%s) still has %d", ErrRowsStillUnder, n.ID, n.Path, len(live))
		}
	}
	var history []string
	if n.Type == model.NodeTypeFile {
		history = versioning.Keys(ctx, s.Store, n.ID)
	}
	if !ownsBytesAt(n.Path) {
		// ⚠⚠ Soft-deleted where it stood (see ownsBytesAt): nothing of this
		// row's is at its path, so whatever is there now arrived later. Only
		// the row goes.
		slog.Info("trash purge: row was deleted in place; leaving its path alone",
			slog.Int64("node_id", n.ID),
			slog.String("path", n.Path))
	} else if !own {
		slog.Info("trash purge: another entry holds what is at this key; only the row goes",
			slog.Int64("node_id", n.ID),
			slog.String("path", n.Path))
	} else if d, ok := drv.(storage.Deleter); ok {
		// The key is the actual on-disk location for trashed rows (the
		// `.filex-trash/...` key after vfDelete's rename). storage_key carries
		// the ORIGINAL path so Restore can put the file back — purging that
		// would look at the wrong key, miss, and leak the trash file.
		if n.Type == model.NodeTypeFile {
			if err := d.Delete(ctx, key); kept(err) {
				return fmt.Errorf("trash: delete %q: %w", key, err)
			} else if err != nil && !storage.Gone(err) {
				// Continue anyway — DB row removal still happens, but
				// log the leftover-object warning.
				slog.Warn("trash storage delete failed",
					slog.Int64("node_id", n.ID),
					slog.String("err", err.Error()))
			}
		} else {
			// Directory/marker cleanup is best-effort — object
			// stores may have a "<key>/" marker, local FS a dir. The
			// files were purged (and counted) row by row above.
			cleanupMarkers(ctx, d, true, key)
		}
	}
	/* calisma:d3 comments */
	// Purge the node's comment rows explicitly (belt and suspenders next
	// to the node_comments FK CASCADE — engines run with FK enforcement
	// on, but an explicit delete keeps the purge self-contained).
	_ = s.Store.DeleteNodeCommentsByNode(ctx, n.ID)
	// Per-node caches, released here because this is the last instant at which
	// the node id is still meaningful — and the first at which "gone for good"
	// is true. Before this call nothing ever removed the cached thumbnail: the
	// `thumbnails` row went with the node via the FK cascade while the JPEG sat
	// in <data>/thumbs forever (issue #18).
	if s.Reclaim != nil {
		s.Reclaim(ctx, n.ID)
	}
	// ⚠ The quota release happens INSIDE HardDeleteNode, in the accounting
	// store (internal/quotastore) — the one place that also counts the bytes
	// when they land. Subtracting here as well would release every purged
	// file twice.
	if err := s.Store.HardDeleteNode(ctx, n.ID); err != nil {
		return err
	}
	// The file's snapshots (`.versions/<id>/`): keyed by the row, not by its
	// path, so they go whether or not the row owned bytes at its path. Up to
	// 0.49 a purge left them on the storage for good (issue #104).
	s.forgetHistory(ctx, n.StorageID, n.ID, history)
	s.grantsGo(ctx, n)
	s.appStateGo(ctx, n)
	return nil
}

// appStateGo removes the apps' per-file records a purged row took into the
// trash: the records at its trash key and below (task #425; the delete
// carried them there). Left there they would be inert, but nothing would ever
// remove them.
//
// A row deleted where it stood went outside filex: its records were never
// carried, they stay on its path (as its grants do, grantsGo), and so they are
// not touched here.
func (s *Service) appStateGo(ctx context.Context, n *model.Node) {
	if !IsTrashPath(n.Path) {
		return
	}
	if _, err := s.Store.DeleteAppPluginStateUnder(ctx, n.StorageID, n.Path); err != nil {
		slog.Warn("trash purge: the apps' records of a purged entry were not removed",
			slog.Int64("node_id", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
	}
}

// grantsGo removes the access a purged row took into the trash: the grants at
// its trash key and below (task #403; a delete into the trash carried them
// there). Each one is written to the audit log at the path it was given on,
// marked in the trash. Left there, they would be inert, but an
// administrator's list of grants would go on naming what is gone.
//
// A row deleted where it stood (ownsBytesAt) went outside filex: its grants
// were never carried, they stay on its path (docs/RBAC.md), and so they are
// not touched here.
func (s *Service) grantsGo(ctx context.Context, n *model.Node) {
	if !IsTrashPath(n.Path) {
		return
	}
	gone, err := s.Store.DeleteFileGrantsUnder(ctx, n.StorageID, n.Path)
	if err != nil {
		slog.Warn("trash purge: the grants of a purged entry were not removed",
			slog.Int64("node_id", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
		return
	}
	for _, g := range gone {
		// Written as shown (GrantPlaces): the path it was given on, marked
		// in the trash, never the trash key. The row is gone by now, so the
		// place comes from n.
		shown := *g
		showIn(&shown, n)
		s.grantGone(ctx, &shown, map[string]any{"reason": "purged"})
	}
}

// CarryLegacyGrants gives the trash entries an older version made their
// grants, once per database (task #403; db.Store.CarryTrashedGrants): up to
// 0.63 a delete into the trash left them on the path the item came from, where
// a new item made under that name reached them. It runs at the start
// (internal/server) and records that it ran (model.SettingTrashGrantsCarried);
// ran answers whether it did now. A failure records nothing, and the next
// start runs it again: what it moved stays moved.
func CarryLegacyGrants(ctx context.Context, store db.Store) (res db.TrashedGrantsCarried, ran bool, err error) {
	done, err := store.GetSetting(ctx, model.SettingTrashGrantsCarried)
	switch {
	case err == nil && done != "":
		return res, false, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return res, false, err
	}
	res, err = store.CarryTrashedGrants(ctx)
	if err != nil {
		return res, true, err
	}
	return res, true, store.UpsertSetting(ctx, model.SettingTrashGrantsCarried, time.Now().UTC().Format(time.RFC3339))
}

// ErrRowsStillUnder: a folder was not purged because live rows still name it
// as their parent, and the cascade would take them with it (purgeOne). The
// purge counts it as held (and failed) and tries again on its next run; Admin
// → Trash lists it (HeldFolders) with the two ways out (Reattach, or putting
// the folder in the trash the ordinary way).
var ErrRowsStillUnder = errors.New("trash: live rows are still under the folder")

// heldLogMax bounds the node ids the run's one held-folders line names.
const heldLogMax = 50

// forgetHistory deletes a purged file's snapshots from its storage.
func (s *Service) forgetHistory(ctx context.Context, storageID, nodeID int64, keys []string) {
	if len(keys) == 0 || s.Resolver == nil {
		return
	}
	if drv, err := s.Resolver(storageID); err == nil {
		versioning.Forget(ctx, s.Store, drv, nodeID, keys)
	}
}

// ownsBytesAt reports whether a trashed row's own bytes can be at p — that is,
// whether p is inside the trash.
//
// A row trashed the ordinary way was renamed into `.filex-trash/`, and its
// bytes are there. A row soft-deleted WHERE IT STOOD never had bytes behind it
// by the time it was: the storage sync's tombstone pass writes one only after
// confirming the file is gone (confirmGone), and the queue's "already missing"
// and "could not trash, deleted outright" branches only after the bytes are.
// So anything at such a path arrived later — a new upload with the old name, a
// restore from backup, a folder that exists again — and deleting it would
// destroy a file nobody deleted; for a folder, recursively. Before this check
// the purge did exactly that, 30 days after the tombstone was written.
func ownsBytesAt(p string) bool { return IsTrashPath(p) }

// Vanished reports whether a deleted row is one whose bytes were never put in
// the trash: it was soft-deleted WHERE IT STOOD, its path still the file's own
// rather than a key inside `.filex-trash/` (ownsBytesAt). The storage sync did
// that to every file it found gone from the storage up to 0.47, and so did the
// branches that delete bytes outright.
//
// ⚠⚠ Such a row is NOT a trash entry (issue #74). The Trash is where deleted
// bytes are kept and can be brought back; a vanished row has none, so listing
// it offered a Restore that could only make a live row for a file that is not
// there. The trash listing leaves it out, Restore refuses it (ErrNotInTrash),
// and the storage sync drops it from the catalogue for good (the retention
// purge would too: purgeOne never touches the backend for it).
//
// A live row is never vanished.
func Vanished(n *model.Node) bool {
	return n != nil && n.DeletedAt != nil && !ownsBytesAt(n.Path)
}

// purgeDirDescendants hard-purges every trashed row still parked under a
// trashed directory's `.filex-trash/...` path (SoftDeleteAndRetag rewrites
// descendants to live there). Files get their storage object deleted and
// quota reclaimed; rows are removed explicitly rather than left to the FK
// cascade. Best-effort throughout: what a file's own delete leaves goes with
// the folder's (purgeOne). own false leaves the storage alone (keyOf).
func (s *Service) purgeDirDescendants(ctx context.Context, dir *model.Node, own bool) {
	prefixes := prefixVariants(dir.Path)
	if len(prefixes) == 0 {
		return
	}
	var descendants []*model.Node
	for offset := 0; ; {
		batch, _, err := s.Store.ListTrashed(ctx, &dir.StorageID, 500, offset)
		if err != nil || len(batch) == 0 {
			break
		}
		for _, c := range batch {
			if c.ID == dir.ID {
				continue
			}
			for _, pfx := range prefixes {
				if strings.HasPrefix(c.Path, pfx) {
					descendants = append(descendants, c)
					break
				}
			}
		}
		if len(batch) < 500 {
			break
		}
		offset += len(batch)
	}
	// Deepest first: a sub-folder's row purged before its contents took them
	// with it through the parent_id cascade, before their quota and their
	// history were released.
	sort.SliceStable(descendants, func(i, j int) bool {
		return strings.Count(strings.Trim(descendants[i].Path, "/"), "/") >
			strings.Count(strings.Trim(descendants[j].Path, "/"), "/")
	})
	var drv storage.Driver
	if s.Resolver != nil {
		drv, _ = s.Resolver(dir.StorageID)
	}
	for _, c := range descendants {
		if c.Type == model.NodeTypeFile && drv != nil && own && ownsBytesAt(c.Path) {
			key, own := s.keyOf(ctx, drv, c)
			if d, ok := drv.(storage.Deleter); ok && own {
				if err := d.Delete(ctx, key); err != nil && !storage.Gone(err) {
					slog.Warn("trash storage delete failed",
						slog.Int64("node_id", c.ID),
						slog.String("err", err.Error()))
				}
			}
		}
		// Same reclamation as purgeOne — a descendant purged through this
		// loop must not leave its cached bytes behind either.
		if s.Reclaim != nil {
			s.Reclaim(ctx, c.ID)
		}
		var history []string
		if c.Type == model.NodeTypeFile {
			history = versioning.Keys(ctx, s.Store, c.ID)
		}
		// Quota release is inside HardDeleteNode (internal/quotastore) — see
		// purgeOne.
		if err := s.Store.HardDeleteNode(ctx, c.ID); err != nil {
			continue
		}
		if drv != nil {
			versioning.Forget(ctx, s.Store, drv, c.ID, history)
		}
	}
}

// prefixVariants returns p as a strict-descendant prefix in both path
// conventions the nodes.path column historically mixes (with/without a
// leading slash).
func prefixVariants(p string) []string {
	norm := strings.TrimRight(path.Clean("/"+strings.Trim(p, "/")), "/")
	if norm == "" || norm == "/" {
		return nil
	}
	rel := strings.TrimPrefix(norm, "/")
	return []string{norm + "/", rel + "/"}
}
