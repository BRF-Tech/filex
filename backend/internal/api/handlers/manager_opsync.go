package handlers

import (
	"context"
	"log/slog"
	"path"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/storage"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// This file implements ops.DBSync on *Manager. The async ops worker
// (backend/internal/ops) calls these AFTER it has moved/deleted/copied the
// bytes on the storage driver, so the DB node index — which directory
// listings read from (Store.ListNodesByParent) — reflects the change.
//
// The logic deliberately reuses the exact same DB mutations the synchronous
// manager handlers (vfMove/vfDelete) perform, so the two code paths can never
// drift again. `src`/`dst` are bare storage-relative paths (no adapter
// prefix), matching what the ops worker holds.
//
// Each sync also routes through the writehook gate with origin "ops", so
// worker-driven copies/moves/deletes emit the same canonical file events
// (and, for copies, the same antivirus enqueue) the synchronous manager
// paths do. The ops worker runs on a background context with no request
// user; the person who queued the op comes back through the context
// (`pending_ops.actor_id` → quotastore.WithActor in ops.execute), and the
// gate addresses the event to them exactly as it would a synchronous one. A row
// queued by nobody (SYSTEM) still carries no actor.
//
// ⚠ They also emit the realtime change frame, which they did not until the
// write-announce audit. Missing it here is not a small thing: an explorer with
// a live socket does not poll (see useRealtime.ts — the 12 s poll is the
// FALLBACK for a dead socket), so a copy or a move a user started from the UI
// finished, updated the row and the index, and left that user's own listing
// showing the old contents until they navigated away and back.
//
// There is no barrier to emitting from here and no missing data: EmitChange
// takes no context and no actor, it fans out to whoever is in the room, and
// storage id + storage-relative path are already parameters of every method
// below. The staged-upload commit path has been emitting from this very
// goroutine all along (upload_staged.go).

// SyncMove updates the moved node's path/parent. Delegates to the same
// helper vfMove uses.
func (h *Manager) SyncMove(ctx context.Context, storageID int64, src, dst string) {
	h.applyDBMove(ctx, storageID, src, dst)
	/* bag:b3 event */
	writehook.OnFileMoved(ctx, storageID, normalizeDBPath(src), normalizeDBPath(dst), path.Base(normalizeDBPath(dst)),
		writehook.OriginOps)
	emitMoved(storageID, normalizeDBPath(src), normalizeDBPath(dst))
}

// NameTaken implements ops.RenameSync: the rule the explorer's rename is
// refused on (destinationTaken), asked again by the worker for a queued one.
func (h *Manager) NameTaken(ctx context.Context, storageID int64, src, dst string) (bool, error) {
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		return false, err
	}
	return destinationTaken(ctx, h.Store, drv, storageID, src, dst)
}

// LiveRow implements ops.RowSync: liveRowTaken, for a job that picks a name.
func (h *Manager) LiveRow(ctx context.Context, storageID int64, rel string) bool {
	return liveRowTaken(ctx, h.Store, storageID)(rel)
}

// SyncRename implements ops.RenameSync: vfRename's catalogue side for a queued
// rename (finishRename).
func (h *Manager) SyncRename(ctx context.Context, storageID int64, src, dst string) {
	h.finishRename(ctx, storageID, src, dst, writehook.OriginOps)
}

// finishRename is everything a rename does once the storage has renamed: the
// rows follow, it is announced as a rename rather than a move (the event
// carries `rename`), and the folder the item is in is told the old and the new
// name. The explorer's rename (vfRename) and a queued one (SyncRename) both end
// here; only who did it (origin) differs.
//
// ⚠ One function, because the two had already drifted: vfRename told the
// folder the REQUEST named (`path`, the listing on the client's screen), not
// the one holding the item, so a rename made from anywhere else — a search
// result, a starred list — reached nobody watching the item's own folder.
func (h *Manager) finishRename(ctx context.Context, storageID int64, src, dst, origin string) {
	h.applyDBMove(ctx, storageID, src, dst)
	announceRename(ctx, storageID, src, dst, origin)
}

// SyncRenameRows and AnnounceRename are of ops.RenameBatchSync too: the two
// halves of finishRename, for a bulk rename, where an item may move twice (it
// waits under a name of the job's own) and is announced once.
func (h *Manager) SyncRenameRows(ctx context.Context, storageID int64, src, dst string) {
	h.applyDBMove(ctx, storageID, src, dst)
}

func (h *Manager) AnnounceRename(ctx context.Context, storageID int64, src, dst string) {
	announceRename(ctx, storageID, src, dst, writehook.OriginOps)
}

// NodeAt implements ops.RenameBatchSync: the live row at rel, 0 for none.
func (h *Manager) NodeAt(ctx context.Context, storageID int64, rel string) int64 {
	n, err := h.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, normalizeDBPath(rel)))
	if err != nil || n == nil {
		return 0
	}
	return n.ID
}

// announceRename tells the write gate and the item's folder that src is called
// dst now.
func announceRename(ctx context.Context, storageID int64, src, dst, origin string) {
	srcClean, dstClean := normalizeDBPath(src), normalizeDBPath(dst)
	/* bag:b3 event */
	writehook.OnFileMoved(ctx, storageID, srcClean, dstClean, path.Base(dstClean),
		origin, map[string]any{"rename": true})
	emitFolderChange(storageID, path.Dir(srcClean), realtime.ChangeEvent{
		Action: "rename", Name: path.Base(srcClean), NewName: path.Base(dstClean),
	})
}

// emitMoved tells both ends of a move. srcClean/dstClean are normalized
// storage-relative paths. A rename inside one folder is the same room twice,
// so it is announced once — carrying both names, which is what lets the hub
// follow a viewer's presence focus across the rename.
func emitMoved(storageID int64, srcClean, dstClean string) {
	ev := realtime.ChangeEvent{
		Action:  "move",
		Name:    path.Base(srcClean),
		NewName: path.Base(dstClean),
	}
	srcDir, dstDir := path.Dir(srcClean), path.Dir(dstClean)
	emitFolderChange(storageID, srcDir, ev)
	if dstDir != srcDir {
		emitFolderChange(storageID, dstDir, ev)
	}
}

// SyncSoftDelete flags the node deleted and retags it to the trash path,
// preserving the original path in storage_key so trash.Service.Restore can
// move the bytes back. Mirrors vfDelete's soft-delete DB branch.
func (h *Manager) SyncSoftDelete(ctx context.Context, storageID int64, src, trashRel string) {
	origClean := normalizeDBPath(src)
	// ⚠ Deferred: the bytes are already in the trash, so every open listing of
	// this folder is wrong whether or not we find a row to retag below.
	defer emitFolderChange(storageID, path.Dir(origClean), realtime.ChangeEvent{
		Action: "delete", Name: path.Base(origClean),
	})
	/* bag:b3 event — the worker already moved the bytes into the trash */
	writehook.OnFileTrashed(ctx, storageID, origClean, path.Base(origClean),
		normalizeDBPath(trashRel), writehook.OriginOps)
	// The rows through the shared implementation (protocolsync.TrashRows),
	// as vfDelete's: a folder's cached subtree leaves the search index with
	// it, and the delete that ends a save by replacement is recognised.
	st, err := h.Store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		st = &model.Storage{ID: storageID}
	}
	h.syncer().TrashRows(ctx, st, src, trashRel)
}

// SyncLeft lists in the trash what a failed delete left there.
func (h *Manager) SyncLeft(ctx context.Context, storageID int64, left []trash.Stray) {
	sy := h.syncer()
	sy.Origin = writehook.OriginOps
	sy.Left(ctx, &model.Storage{ID: storageID}, left)
}

// SyncHardDelete drops the rows of an item whose bytes are gone for good: the
// driver could not trash them and deleted them outright, they were already
// missing, or a move across storages took them away. Mirrors vfDelete's
// branches for the same three cases (dropGoneRows).
//
// ⚠⚠ Issue #104: it used to soft-delete the one row WHERE IT STOOD. That row
// had no bytes in `.filex-trash/`, so it was a trash entry nothing could
// restore (issue #74's shape, written by filex itself), and for a folder only
// the folder's row was touched: its contents stayed live under a deleted
// parent, still counted, still found by search, until a scan noticed.
func (h *Manager) SyncHardDelete(ctx context.Context, storageID int64, src string) {
	origClean := normalizeDBPath(src)
	defer emitFolderChange(storageID, path.Dir(origClean), realtime.ChangeEvent{
		Action: "delete", Name: path.Base(origClean),
	})
	if name, ok := h.dropGoneRows(ctx, storageID, src); ok {
		/* bag:b3 event — only when the index actually reflected the file */
		writehook.OnFileDeleted(ctx, storageID, origClean, name, writehook.OriginOps)
	}
}

// SecondRow implements ops.SecondRowSync (protocolsync.SecondRow).
func (h *Manager) SecondRow(ctx context.Context, storageID int64, drv storage.Driver, src string, cause error) bool {
	st, err := h.Store.GetStorage(ctx, storageID)
	return err == nil && st != nil && h.syncer().SecondRow(ctx, st, drv, src, cause)
}

// SyncMovedAway implements ops.MovedAwaySync: the source of a move to another
// storage is gone, and so are the grants written about it
// (protocolsync.GrantsLeave, the AI/MCP move's own end too). The apps'
// per-file records go with the item to where it landed
// (protocolsync.AppStateLeave, task #425).
func (h *Manager) SyncMovedAway(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string) {
	st, err := h.Store.GetStorage(ctx, srcStorageID)
	if err != nil || st == nil {
		slog.Warn("manager: moved away: storage lookup",
			slog.Int64("storage", srcStorageID), slog.String("path", src))
		return
	}
	sy := protocolsync.New(h.Store, h.Index, nil, writehook.OriginOps)
	sy.AppStateLeave(ctx, st, src, dstStorageID, dst)
	sy.GrantsLeave(ctx, st, src, dstStorageID, dst)
}

var _ ops.MovedAwaySync = (*Manager)(nil)

// dropGoneRows removes from the catalogue, for good, the row at rel and every
// row below it, once their bytes are gone from the storage
// (protocolsync.DeleteRows: deepest first, each file's quota released, the
// search index and the snapshots under `.versions/` with them). It reports
// the item's name and whether there was a row.
func (h *Manager) dropGoneRows(ctx context.Context, storageID int64, rel string) (string, bool) {
	st, err := h.Store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		slog.Warn("manager: drop rows: storage lookup",
			slog.Int64("storage", storageID), slog.String("path", rel))
		return "", false
	}
	return protocolsync.New(h.Store, h.Index, nil, writehook.OriginManager).
		WithResolver(h.StorageResolver).
		DeleteRows(ctx, st, rel)
}

// SyncCopy inserts a DB node for a freshly written copy, cloning the source
// node's type/size/mime. Idempotent: a node already at dst is left alone (a
// later background sync would reconcile anyway).
// SyncCopyAcross mirrors a copy whose ends live in two different storages —
// the cross-depo paste. The node is created under the DESTINATION storage,
// with the type/size/mime read from the source storage's node when there is
// one; there need not be (a folder nobody has browsed yet has no row), so the
// driver's own Stat is the fallback rather than a reason to skip the mirror.
// Skipping it is what leaves a pasted file invisible until the next scan.
func (h *Manager) SyncCopyAcross(ctx context.Context, srcStorageID int64, src string, dstStorageID int64, dst string) {
	if srcStorageID == dstStorageID {
		h.SyncCopy(ctx, srcStorageID, src, dst)
		return
	}
	dstClean := normalizeDBPath(dst)
	dstHash := pathkey.Hash(dstStorageID, dstClean)
	if existing, _ := h.Store.GetNodeByPath(ctx, dstStorageID, dstHash); existing != nil {
		return
	}
	// ⚠ ensureDirChain, not lookupDirID: the destination folder may have no
	// node row yet (nobody has browsed that depo), and giving up there is what
	// leaves a pasted file invisible. At the storage root the parent is "" and
	// this correctly returns nil — `path.Dir` on a bare basename would say "."
	// and find nothing.
	parentID, err := h.ensureDirChain(ctx, dstStorageID, path.Dir(dstClean))
	if err != nil {
		return
	}
	n := &model.Node{
		StorageID: dstStorageID,
		ParentID:  parentID,
		Name:      path.Base(dstClean),
		Path:      dstClean,
		PathHash:  dstHash,
		Type:      model.NodeTypeFile,
	}
	srcClean := normalizeDBPath(src)
	if srcNode, serr := h.Store.GetNodeByPath(ctx, srcStorageID, pathkey.Hash(srcStorageID, srcClean)); serr == nil && srcNode != nil {
		n.Type, n.Size, n.Mime = srcNode.Type, srcNode.Size, srcNode.Mime
		// Same fallback as the same-storage copy below: only when the queue row
		// does not name the person who asked.
		if quotastore.OwnerFrom(ctx) <= 0 {
			if owner, oerr := h.Store.GetNodeOwner(ctx, srcNode.ID); oerr == nil && owner != nil && *owner > 0 {
				ctx = quotastore.WithOwner(ctx, *owner)
			}
		}
	} else {
		// No cached source row — ask the destination driver what actually
		// landed. Guessing "file, 0 bytes" would put a wrong size in the
		// listing and in the quota.
		h.describeLanded(ctx, dstStorageID, n)
	}
	h.describeCopy(ctx, dstStorageID, n)
	if created, cerr := h.Store.CreateNode(ctx, n); cerr == nil && created != nil {
		h.indexNode(ctx, created)
		writehook.OnFileWritten(ctx, dstStorageID, created, writehook.OriginOps, writehook.Created,
			map[string]any{"copy": true, "from": srcClean, "cross_storage": true})
		// ⚠ The DESTINATION storage's room. Emitting on srcStorageID here
		// would tell the wrong depo about a file it never received.
		emitFolderChange(dstStorageID, path.Dir(dstClean), realtime.ChangeEvent{
			Action: "upload", Name: created.Name,
		})
	}
}

func (h *Manager) SyncCopy(ctx context.Context, storageID int64, src, dst string) {
	dstClean := normalizeDBPath(dst)
	dstHash := pathkey.Hash(storageID, dstClean)
	srcClean := normalizeDBPath(src)
	srcNode, _ := h.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, srcClean))
	// A copy is a NEW FILE, so the person who made the copy owns it — not the
	// person who owned the original. The copier reaches this server-lifetime
	// worker context through `pending_ops.actor_id` (migration 00038), which
	// ops.execute puts back on the context before calling us.
	//
	// ⚠ The old rule is kept as a FALLBACK, not deleted: a queue row written
	// before the column existed names nobody, and billing such a copy to the
	// source's owner is still better than leaving a second set of real bytes
	// uncounted. An unowned source stays unowned, exactly as the original is.
	if srcNode != nil && quotastore.OwnerFrom(ctx) <= 0 {
		if owner, oerr := h.Store.GetNodeOwner(ctx, srcNode.ID); oerr == nil && owner != nil && *owner > 0 {
			ctx = quotastore.WithOwner(ctx, *owner)
		}
	}
	top, _ := h.Store.GetNodeByPath(ctx, storageID, dstHash)
	if top == nil {
		// Same reasoning as SyncCopyAcross: `path.Dir("orig-copy.txt")` is "." —
		// a directory that is never in the index — so a copy pasted at the
		// STORAGE ROOT found no parent and was never mirrored. `path.Dir("/orig-copy.txt")`
		// is "/", which ensureDirChain reads as the root.
		parentID, err := h.ensureDirChain(ctx, storageID, path.Dir(dstClean))
		if err != nil {
			return
		}
		n := &model.Node{
			StorageID: storageID,
			ParentID:  parentID,
			Name:      path.Base(dstClean),
			Path:      dstClean,
			PathHash:  dstHash,
			Type:      model.NodeTypeFile,
		}
		if srcNode != nil {
			n.Type, n.Size, n.Mime = srcNode.Type, srcNode.Size, srcNode.Mime
		} else if !h.describeLanded(ctx, storageID, n) {
			// ⚠ A source with no row is not a reason to mirror nothing — a
			// storage mid-first-walk serves its listings from the driver, so a
			// user can copy what the cache has never seen. Only when the
			// destination cannot say what landed either is there no honest row
			// to write; the next sync pass catalogues it.
			slog.Warn("manager: copy mirror skipped, nothing describes the copy",
				slog.Int64("storage", storageID), slog.String("path", dstClean))
			return
		}
		h.describeCopy(ctx, storageID, n)
		if srcNode != nil && n.Type == model.NodeTypeFile && n.Size == srcNode.Size && h.StorageResolver != nil {
			// The storage made the copy itself: the bytes are the source's,
			// and so is its digest while the source is what it was.
			if drv, derr := h.StorageResolver(storageID); derr == nil {
				n.SHA256 = h.syncer().DigestOf(ctx, storageID, drv, strings.TrimPrefix(srcClean, "/"))
			}
		}
		created, err := h.Store.CreateNode(ctx, n)
		if err != nil || created == nil {
			return
		}
		h.indexNode(ctx, created)
		/* bag:b3 event + koru:k2 av — a copy writes fresh bytes; the gate
		   itself skips directories, so folder-copy rows stay silent. */
		writehook.OnFileWritten(ctx, storageID, created, writehook.OriginOps, writehook.Created,
			map[string]any{"copy": true, "from": srcClean})
		if created.Type == model.NodeTypeDirectory {
			writehook.OnFolderCopied(ctx, storageID, srcClean, dstClean, writehook.OriginOps, false)
		}
		emitFolderChange(storageID, path.Dir(dstClean), realtime.ChangeEvent{
			Action: "upload", Name: created.Name,
		})
		top = created
	}
	// ⚠ Not only on a fresh top row: a worker that died between the top row and
	// the subtree replays into an existing folder row, and the subtree still
	// has to land. The walk leaves rows it already has alone.
	if top.Type == model.NodeTypeDirectory {
		h.mirrorCopiedTree(ctx, storageID, dstClean, top.ID)
	}
}

// mirrorCopiedTree catalogues every descendant of a copied DIRECTORY.
//
// A same-storage copy is ONE driver call that writes the whole subtree, so —
// unlike the cross-storage transfer, whose per-node hooks call SyncCopyAcross
// for each file — there is no per-node signal to mirror from. Recording only
// the top row left the tree on the disk with one row in the index, and
// listings are cache-first once a storage has synced: the copied folder OPENED
// EMPTY until the next sync pass.
//
// It reads the DESTINATION, through the sync walk itself (sync.CatalogueTree):
// what landed is the only honest account, and the walk's rules — including
// cataloguing an encrypted folder's marker before any sibling — then hold for
// copies too. Descendants are billed to the owner on ctx and handed to the
// antivirus queue exactly as scanned-in files are.
func (h *Manager) mirrorCopiedTree(ctx context.Context, storageID int64, dirClean string, dirID int64) {
	if h.StorageResolver == nil {
		return
	}
	st, err := h.Store.GetStorage(ctx, storageID)
	if err != nil || st == nil {
		slog.Warn("manager: copy mirror skipped, storage lookup failed",
			slog.Int64("storage", storageID), slog.String("path", dirClean))
		return
	}
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		slog.Warn("manager: copy mirror skipped, storage driver unavailable",
			slog.Int64("storage", storageID), slog.String("path", dirClean), slog.String("err", err.Error()))
		return
	}
	parent := dirID
	if err := syncpkg.CatalogueTree(ctx, h.Store, h.Index, enqueueAntivirusScan, st, drv, dirClean, &parent); err != nil {
		// The op still reports OK and nothing else tells anyone the folder is
		// only partly listed; the next sync pass completes it.
		slog.Warn("manager: copy mirror incomplete, the copied folder lists partly until the next sync",
			slog.Int64("storage", storageID), slog.String("path", dirClean), slog.String("err", err.Error()))
	}
}

// describeLanded fills n's kind, size and mime from what the destination
// driver says is at n.Path, and reports whether it could. It is the answer a
// copy mirror falls back on when the cache has no row for the source.
func (h *Manager) describeLanded(ctx context.Context, storageID int64, n *model.Node) bool {
	if h.StorageResolver == nil {
		return false
	}
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		return false
	}
	o, err := drv.Stat(ctx, strings.TrimPrefix(n.Path, "/"))
	if err != nil {
		return false
	}
	n.Size, n.Mime = o.Size, o.Mime
	if o.Kind == storage.KindDirectory {
		n.Type = model.NodeTypeDirectory
		n.Size = 0
	}
	return true
}

// describeCopy fills a copied file's size, etag and modification time from
// what landed. A row without them is taken for changed by the next scan, which
// would drop the digest recorded with it. A driver that cannot be asked leaves
// n as the source described it.
func (h *Manager) describeCopy(ctx context.Context, storageID int64, n *model.Node) {
	if n.Type != model.NodeTypeFile || h.StorageResolver == nil {
		return
	}
	drv, err := h.StorageResolver(storageID)
	if err != nil {
		return
	}
	o, err := drv.Stat(ctx, strings.TrimPrefix(n.Path, "/"))
	if err != nil || o.Kind == storage.KindDirectory {
		return
	}
	n.Size, n.Etag = o.Size, o.Etag
	if !o.Mtime.IsZero() {
		n.BackendMtime = &o.Mtime
	}
}

// syncer is the catalogue bookkeeping the explorer's mutations share with
// every protocol (protocolsync.Syncer), with this handler's index, resolver
// and thumbnail pipeline. A plain move regenerates no thumbnail; a rename
// that ends a save by replacement changes the document's bytes, and it does.
func (h *Manager) syncer() *protocolsync.Syncer { return h.Syncer() }

// Syncer is syncer for a job outside this package (internal/rewind).
func (h *Manager) Syncer() *protocolsync.Syncer {
	thumbs, _ := h.Thumbs.(*thumb.Pipeline)
	return protocolsync.New(h.Store, h.Index, thumbs, writehook.OriginManager).
		WithResolver(h.StorageResolver)
}
