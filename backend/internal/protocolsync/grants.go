package protocolsync

import (
	"context"
	"log/slog"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// Access written about the item goes where the item goes (task #403).
//
// A grant (docs/RBAC.md) names a path, and until 0.64 a rename or a move left
// it on the path the item had left: the people it was shared with lost it,
// and a new folder made under the old name let them into that one instead.
// The shares, comments, versions, tags and stars were never affected: they
// are keyed by the catalogue row, which a move keeps.
//
//   - Inside one storage the grants are rewritten to the new path (moveGrants,
//     from MoveRows, where every surface's rename and move ends: the explorer,
//     the queue, WebDAV, SFTP, FTPS, NFS, the AI/MCP tools, a draft's save).
//   - To another storage they are removed with the source (GrantsLeave): a
//     move between storages is a copy and a delete, and the source row's
//     shares, comments and stars go with it the same way. They are not given
//     again on the destination: whoever moved the item need not be allowed to
//     give access there.
//   - Deleted for good, they go with the item (GrantsPurged): from DeleteRows,
//     where every delete that does not keep the bytes ends (the explorer's,
//     the queue's, the AI/MCP tools', WebDAV, SFTP, FTPS, NFS and the S3
//     gateway's).
//   - Deleted into the trash, they go to the item's trash key with its rows
//     (db: SoftDeleteAndRetag), where they reach nothing live; the trash's
//     restore brings them back and its purge removes them
//     (internal/trash; TrashGrantsGone writes those to the audit log).
//   - A rename or a delete made outside filex (on the disk, then found by a
//     scan) is not a move or a purge to the catalogue: the grants stay on the
//     old path. A storage that went away for a while looks the same to a
//     scan, and taking its grants then would take them for good.

// Audit actions for a grant a move removed: the wording an administrator's
// revoke on Admin → Folder access is filed under (auth/audit_middleware.go),
// so the log names it the same way, with the reason in the metadata.
const (
	auditGrantDelete      = "grants.delete"
	auditGroupGrantDelete = "group_grant.delete"
)

// moveGrants is MoveRows' half for the grants. srcClean and dstClean are
// NormalizePath's form; the store takes them in any form.
func (s *Syncer) moveGrants(ctx context.Context, st *model.Storage, srcClean, dstClean string) {
	res, err := s.Store.MoveFileGrants(ctx, st.ID, srcClean, dstClean)
	if err != nil {
		s.warn("the grants did not follow a move",
			slog.Int64("storage", st.ID), slog.String("from", srcClean), slog.String("to", dstClean),
			slog.String("err", err.Error()))
		return
	}
	for _, g := range res.Replaced {
		s.auditGrantGone(ctx, g, map[string]any{
			"reason": "replaced_by_moved_grant",
			"from":   db.GrantRel(srcClean),
			"to":     db.GrantRel(dstClean),
		})
	}
}

// GrantsLeave removes the grants at rel and below on st once a move has
// carried the item to another storage and deleted the source (ops'
// cross-storage move, the AI/MCP move between storages). Each one removed is
// written to the audit log with where the item went. Best effort, like every
// method here: the bytes have moved.
//
// ⚠ Before the source's rows are dropped with DeleteRows, which would remove
// them as a purge (ops.crossTransfer), or with DeleteRowsKeepGrants
// (aiOps.moveAcross): the audit log says where they went.
func (s *Syncer) GrantsLeave(ctx context.Context, st *model.Storage, rel string, toStorageID int64, toRel string) {
	defer s.recoverSync("grants leave", st, rel)
	s.grantsGone(ctx, st, rel, map[string]any{
		"reason":        "moved_to_another_storage",
		"to_storage_id": toStorageID,
		"to_path":       db.GrantRel(toRel),
	})
}

// GrantsPurged removes the grants at rel and below on st once the item there
// is deleted for good without the trash (DeleteRows), each one written to the
// audit log (reason `purged`). What is in the trash from under rel keeps its
// grants at its own trash key.
func (s *Syncer) GrantsPurged(ctx context.Context, st *model.Storage, rel string) {
	defer s.recoverSync("grants purged", st, rel)
	s.grantsGone(ctx, st, rel, map[string]any{"reason": "purged"})
}

// TrashGrantsGone is the trash's GrantsGone (trash.OnGrantGone, wired in
// internal/server): a grant the trash's purge or restore removed is written
// to the audit log the way DeleteRows writes the ones it removes.
func TrashGrantsGone(store db.Store) trash.OnGrantGone {
	sy := New(store, nil, nil, originTrash)
	return func(ctx context.Context, g *model.FileGrant, meta map[string]any) {
		m := make(map[string]any, len(meta)+6)
		for k, v := range meta {
			m[k] = v
		}
		sy.auditGrantGone(ctx, g, m)
	}
}

// originTrash names the trash's purge in the log and the audit metadata.
const originTrash = "trash"

// grantsGone removes the grants at rel and below and writes each one to the
// audit log with meta (a copy each).
func (s *Syncer) grantsGone(ctx context.Context, st *model.Storage, rel string, meta map[string]any) {
	gone, err := s.Store.DeleteFileGrantsUnder(ctx, st.ID, rel)
	if err != nil {
		s.warn("the grants of an item gone from this storage were not removed",
			slog.Int64("storage", st.ID), slog.String("path", rel), slog.Any("reason", meta["reason"]),
			slog.String("err", err.Error()))
		return
	}
	for _, g := range gone {
		m := make(map[string]any, len(meta)+6)
		for k, v := range meta {
			m[k] = v
		}
		s.auditGrantGone(ctx, g, m)
	}
}

// auditGrantGone writes one removed grant to the audit log, as done by the
// person the work is done for (the request's user, or the queue row's). A
// grant on something in the trash is written as every screen shows it
// (trash.GrantPlaces): the path it was given on, `in_trash` and the trash
// entry, never the trash key.
func (s *Syncer) auditGrantGone(ctx context.Context, g *model.FileGrant, meta map[string]any) {
	if trash.IsTrashPath(g.PathPrefix) {
		shown := *g
		trash.NewGrantPlaces(s.Store).Show(ctx, &shown)
		g = &shown
	}
	if g.InTrash {
		meta["in_trash"] = true
		if g.TrashEntryID != 0 {
			meta["trash_entry_id"] = g.TrashEntryID
		}
	}
	action, target := auditGrantDelete, "grant"
	meta["user_id"] = g.UserID
	if g.GroupID != 0 {
		action, target = auditGroupGrantDelete, "group_grant"
		delete(meta, "user_id")
		meta["group_id"] = g.GroupID
	}
	meta["storage_id"] = g.StorageID
	meta["path"] = g.PathPrefix
	meta["level"] = g.Level
	meta["origin"] = s.Origin
	var by *int64
	if u := auth.UserFrom(ctx); u != nil {
		id := u.ID
		by = &id
	} else if id := quotastore.ExplicitActorFrom(ctx); id > 0 {
		by = &id
	}
	if err := s.Store.InsertAuditEntry(ctx, &model.AuditEntry{
		UserID: by, Action: action, TargetType: target, TargetID: strconv.FormatInt(g.ID, 10), Metadata: meta,
	}); err != nil {
		s.warn("a grant a move removed was not written to the audit log",
			slog.Int64("grant", g.ID), slog.String("err", err.Error()))
	}
}
