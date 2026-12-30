package protocolsync

import (
	"context"
	"log/slog"

	"github.com/brf-tech/filex/backend/internal/model"
)

// An app's per-file records go where the item goes (task #425).
//
// An app keeps small records on a file (state_set: "waiting for a signature",
// a person's to-do, a counter), and they name it by its PATH
// (app_plugin_state; db app_state_move_sql.go). The page about them promises
// they "move and vanish with it" (docs/PLUGIN-KIT.md); up to 0.65.1 nothing
// moved them, so a renamed or moved file lost its records and a new item made
// under the old name answered with them. They now follow the rule the grants
// follow (grants.go), at the same places:
//
//   - Inside one storage they are rewritten to the new path (moveAppState,
//     from MoveRows, where every surface's rename and move ends: the explorer,
//     the queue, WebDAV, SFTP, FTPS, NFS, the AI/MCP tools, a draft's save).
//     The records at the destination go first: they named what stood there.
//   - To another storage they go WITH the item (AppStateLeave, from the
//     queue's and the AI/MCP tools' moves between storages, where the grants
//     are removed instead): a record is the app's note about the document,
//     not access to anything, and the move is the same document's.
//   - Deleted for good, they go with the item (AppStatePurged, from
//     DeleteRows).
//   - Deleted into the trash, they go to the item's trash key: inside
//     SoftDeleteAndRetag for an item with a row, from TrashRows (and the
//     explorer's and the queue's own trash) for one without; the restore
//     brings them back, the purge removes them (internal/trash).
//   - A rename or a delete made outside filex (on the disk, then found by a
//     scan) is not a move or a purge to the catalogue: the records stay on
//     the old path, as the grants do.

// moveAppState is MoveRows' half for the apps' records. srcClean and dstClean
// are NormalizePath's form; the store takes them in any form.
func (s *Syncer) moveAppState(ctx context.Context, st *model.Storage, srcClean, dstClean string) {
	s.tellMoved(ctx, st.ID, srcClean, st.ID, dstClean)
	if s.Store == nil {
		return
	}
	if _, err := s.Store.MoveAppPluginState(ctx, st.ID, srcClean, st.ID, dstClean); err != nil {
		s.warn("the apps' records did not follow a move",
			slog.Int64("storage", st.ID), slog.String("from", srcClean), slog.String("to", dstClean),
			slog.String("err", err.Error()))
	}
}

// AppStateLeave carries the apps' records at rel and below on st to toRel on
// the storage toStorageID, once a move to another storage has deleted the
// source (ops' cross-storage move through handlers.Manager.SyncMovedAway, the
// AI/MCP move between storages). Best effort, like every method here: the
// bytes have moved.
//
// ⚠ Before the source's rows are dropped with DeleteRows, which would remove
// the records as a purge (ops.crossTransfer), or with DeleteRowsKeepGrants,
// which leaves them for this (aiOps.moveAcross). Only once the source is
// gone: a move that kept its source (a skipped entry, a failed delete) keeps
// the records there, with the file they are about.
func (s *Syncer) AppStateLeave(ctx context.Context, st *model.Storage, rel string, toStorageID int64, toRel string) {
	defer s.recoverSync("app state leave", st, rel)
	s.tellMoved(ctx, st.ID, NormalizePath(rel), toStorageID, NormalizePath(toRel))
	if s.Store == nil {
		return
	}
	if _, err := s.Store.MoveAppPluginState(ctx, st.ID, NormalizePath(rel), toStorageID, NormalizePath(toRel)); err != nil {
		s.warn("the apps' records did not follow a move to another storage",
			slog.Int64("storage", st.ID), slog.String("from", rel),
			slog.Int64("to_storage", toStorageID), slog.String("to", toRel),
			slog.String("err", err.Error()))
	}
}

// AppStatePurged removes the apps' records at rel and below on st once the
// item there is deleted for good without the trash (DeleteRows). What is in
// the trash from under rel keeps its records at its own trash key.
func (s *Syncer) AppStatePurged(ctx context.Context, st *model.Storage, rel string) {
	defer s.recoverSync("app state purged", st, rel)
	if s.Store == nil {
		return
	}
	if _, err := s.Store.DeleteAppPluginStateUnder(ctx, st.ID, NormalizePath(rel)); err != nil {
		s.warn("the apps' records of an item deleted for good were not removed",
			slog.Int64("storage", st.ID), slog.String("path", rel), slog.String("err", err.Error()))
	}
}

// AppStateIntoTrash carries the apps' records at rel and below on st to the
// trash entry at trashRel, for an item whose bytes went to the trash while the
// catalogue had no row for it (nothing for SoftDeleteAndRetag to retag, which
// carries them for an item it has). Without it the records stayed on the path
// for the next item made there.
func (s *Syncer) AppStateIntoTrash(ctx context.Context, st *model.Storage, rel, trashRel string) {
	defer s.recoverSync("app state into trash", st, rel)
	if s.Store == nil {
		return
	}
	s.Store.AppStateIntoTrash(ctx, st.ID, NormalizePath(rel), NormalizePath(trashRel))
}
