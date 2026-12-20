package writehook

import (
	"context"
	"fmt"
	"path"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/model"
)

// The file activity log (internal/activity, GitHub #191) is written from this
// gate, beside the file events: every surface that writes, moves, deletes or
// trashes a file already announces it here exactly once per operation, with
// its origin, so the log has one row per operation on every protocol without
// a second set of call sites to drift from the first.
//
// ⚠ The rows come from the gate functions, not from emit: emit is the
// notification sink and does nothing when no sink is configured, and the log
// must not depend on whether anyone listens.

// recordWritten is the row of a write the gate announced: a new file, new
// bytes for one, a copy or a version put back.
func recordWritten(ctx context.Context, storageID int64, node *model.Node, origin string, kind WriteKind, userID int64, meta []map[string]any) {
	m := mergeMeta("", meta)
	e := activity.Entry{
		StorageID: activity.Int64(storageID),
		Protocol:  activity.ProtocolOf(ctx, origin),
		Action:    activity.ActionCreate,
		Path:      node.Path,
		SizeAfter: activity.Int64(node.Size),
	}
	if kind == Replaced {
		e.Action = activity.ActionModify
		e.SizeBefore = node.PrevSize
	}
	if userID > 0 {
		e.UserID = activity.Int64(userID)
	}
	switch {
	case m["restored_version_id"] != nil:
		e.Action = activity.ActionVersionRestore
		e.Version = fmt.Sprint(m["restored_version_id"])
	case m["copy"] == true:
		e.Action = activity.ActionCopy
		if from, _ := m["from"].(string); from != "" {
			e.Path, e.DestPath = from, node.Path
		}
		if m["cross_storage"] == true {
			e.Detail = map[string]any{"cross_storage": true}
		}
	}
	activity.Record(ctx, e)
}

func recordMoved(ctx context.Context, storageID int64, oldPath, newPath, origin string, meta []map[string]any) {
	action := activity.ActionMove
	if mergeMeta("", meta)["rename"] == true || path.Dir(oldPath) == path.Dir(newPath) {
		action = activity.ActionRename
	}
	activity.Record(ctx, activity.Entry{
		StorageID: activity.Int64(storageID),
		Protocol:  activity.ProtocolOf(ctx, origin),
		Action:    action,
		Path:      oldPath,
		DestPath:  newPath,
	})
}

func recordGone(ctx context.Context, storageID int64, p, origin, action string) {
	activity.Record(ctx, activity.Entry{
		StorageID: activity.Int64(storageID),
		Protocol:  activity.ProtocolOf(ctx, origin),
		Action:    action,
		Path:      p,
	})
}

// OnFolderCreated records a folder someone made, on any surface. It is the
// activity log's row only: a new folder is no file event (nothing is
// notified, no webhook is called), as it never was.
func OnFolderCreated(ctx context.Context, storageID int64, p, origin string) {
	activity.Record(ctx, activity.Entry{
		StorageID: activity.Int64(storageID),
		Protocol:  activity.ProtocolOf(ctx, origin),
		Action:    activity.ActionMkdir,
		Path:      p,
	})
}

// OnFolderCopied records a folder copied inside its storage (its contents
// with it, one driver call) as one row of the activity log. The write gate is
// silent for folders, so a copied folder had no row. A copy to another storage
// travels file by file, and each file it writes is a row of its own.
func OnFolderCopied(ctx context.Context, storageID int64, from, to, origin string, crossStorage bool) {
	e := activity.Entry{
		StorageID: activity.Int64(storageID),
		Protocol:  activity.ProtocolOf(ctx, origin),
		Action:    activity.ActionCopy,
		Path:      from,
		DestPath:  to,
	}
	if crossStorage {
		e.Detail = map[string]any{"cross_storage": true}
	}
	activity.Record(ctx, e)
}
