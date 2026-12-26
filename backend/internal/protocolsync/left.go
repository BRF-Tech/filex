package protocolsync

import (
	"context"
	"log/slog"
	"mime"
	"path"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Left lists in the trash what a failed delete left there (trash.Undo), so that
// it can be restored or purged. Every surface's failed delete ends here.
//
// ⚠⚠ A row follows its file only when the storage has nothing at the old place
// any more. It used to follow in every case: a delete the storage refused
// halfway, on a file it had copied and not removed, took the row of a file
// that was still in its folder, and the file left every list.
func (s *Syncer) Left(ctx context.Context, st *model.Storage, left []trash.Stray) {
	for _, l := range left {
		from, key := NormalizePath(l.From), NormalizePath(l.Key)
		if l.Gone {
			if name, ok := s.TrashRows(ctx, st, from, key); ok {
				writehook.OnFileTrashed(ctx, st.ID, from, name, key, s.Origin)
				emitChange(st.ID, ParentOf(from), realtime.ChangeEvent{Action: "delete", Name: path.Base(from)})
				continue
			}
		}
		s.trashEntry(ctx, st, from, key, l)
	}
}

// trashEntry makes key's own entry in the trash, beside the row of the file
// that is at from. A second call for the same key makes none: a server killed
// while it was putting a delete back does it again at the next start.
//
// ⚠ Not SoftDeleteAndRetag, which also takes the access and the apps' records
// at from into the trash: they belong to the file that is there.
func (s *Syncer) trashEntry(ctx context.Context, st *model.Storage, from, key string, l trash.Stray) {
	hash := pathkey.Hash(st.ID, key)
	if had, err := s.Store.GetNodeByPathIncludingDeleted(ctx, st.ID, hash); err == nil && had != nil {
		return
	}
	n := &model.Node{
		StorageID:  st.ID,
		Name:       path.Base(key),
		Path:       key,
		PathHash:   hash,
		StorageKey: from,
		Type:       model.NodeTypeFile,
		Size:       l.Size,
		Mime:       mime.TypeByExtension(path.Ext(from)),
		SyncState:  model.SyncStateSynced,
	}
	if l.Dir {
		n.Type, n.Size, n.Mime = model.NodeTypeDirectory, 0, ""
	}
	// The bytes count for the owner of the file they are of, not for the
	// person who deletes.
	var owner int64
	if at, err := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, from)); err == nil && at != nil && at.OwnerID != nil {
		owner = *at.OwnerID
	}
	err := s.Store.WithTx(ctx, func(ctx context.Context) error {
		owned := quotastore.WithActor(quotastore.WithOwner(ctx, owner), quotastore.ActorFrom(ctx))
		made, err := s.Store.CreateNode(owned, n)
		if err != nil {
			return err
		}
		return s.Store.SoftDeleteNode(ctx, made.ID)
	})
	if err != nil {
		s.warn("entry for what a failed delete left in the trash", slog.String("path", from),
			slog.String("key", key), slog.String("err", err.Error()))
	}
}
