// Package protocolsync keeps the DB node cache, the search index, the
// thumbnails and the write hooks in step with what a protocol server just did
// to the bytes.
//
// # Why this is one package and not one per protocol
//
// A write is not "put the bytes down". It also has to upsert the node row,
// create any missing parent directory rows, index the result, dispatch a
// thumbnail, and fire the write hook that drives versioning, antivirus,
// webhooks and notify. Listings read the DB cache, so a write that skips it is
// invisible in the UI until the next scheduled sync run.
//
// All of that lived in internal/dav/dbsync.go, written for the one protocol
// filex had. S3, SFTP, FTPS, NFS and FUSE each need exactly the same thing,
// and a copy per protocol means every future fix has to be made five times.
// The fifth one is the one somebody forgets, and the symptom is silent: the
// file is there, so nothing looks broken — it is merely unindexed, has no
// thumbnail, and counts against nobody's quota.
//
// # Contract
//
// Every method is BEST EFFORT and never returns an error: the bytes already
// landed on the driver, so failing the protocol response afterwards would
// report a failure for an operation that succeeded. Failures are logged and
// the sync worker reconciles later. Panics are contained for the same reason.
//
// ⚠ The origin string is per protocol and must be a NEW writehook constant,
// never a borrowed one — the audit trail's answer to "which protocol wrote
// this" is exactly that field.
//
// # Telling the people who are looking
//
// Updating the catalogue is only half of "the rest of the system knows". The
// other half is the realtime hub: an explorer with a live WebSocket does NOT
// poll — it re-lists a folder only when a change frame arrives for it (see
// packages/core/src/composables/useRealtime.ts, where the 12 s poll is the
// FALLBACK for a socket that has failed). So a write that updates the row and
// the index but announces nothing leaves every open viewer showing the old
// listing until the person navigates away and back. The periodic sync does not
// rescue that either: it repairs rows and the index, and emits nothing at all.
//
// Emission therefore lives here rather than in each protocol, for the same
// reason the bookkeeping does.
package protocolsync

import (
	"context"
	"log/slog"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nameturn"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// ChangeEmitter is the minimal realtime surface this package needs to tell
// open explorers that a folder changed. *realtime.Hub satisfies it, and it is
// the SAME hub the HTTP mutation handlers publish to — this is not a second
// mechanism, it is the existing one reached from a package that cannot import
// internal/api/handlers.
type ChangeEmitter interface {
	EmitChange(storageID int64, dir string, ev realtime.ChangeEvent)
}

// changeEmitter is the process-wide, optional sink; nil until the server wires
// the hub, which keeps every call site nil-safe and every existing test
// unchanged.
//
// A package-level sink rather than a field on Syncer, for one concrete reason:
// the S3 handler is constructed at the very top of api.BuildRouter (chi
// requires middleware before routes) — before the hub exists — and the SFTP,
// FTPS and NFS servers are constructed in internal/server entirely. A field
// would make correctness depend on construction order. Reading the var at emit
// time does not.
var changeEmitter ChangeEmitter

// SetChangeEmitter installs the realtime emitter shared by every protocol
// Syncer. Call once at startup, beside handlers.SetChangeEmitter. nil disables
// emission.
func SetChangeEmitter(e ChangeEmitter) { changeEmitter = e }

// emitChange publishes ev for (storageID, dir) when an emitter is wired. dir
// may be spelled any way — relative, leading slash, "" at the root — the hub
// normalizes it to the room key.
func emitChange(storageID int64, dir string, ev realtime.ChangeEvent) {
	if changeEmitter != nil {
		changeEmitter.EmitChange(storageID, dir, ev)
	}
}

// emitMoved tells both ends of a move.
//
// ⚠ The two rooms get DIFFERENT names, and it matters. The source room hears
// the name that left plus the name it became, which is what lets the hub carry
// a viewer's presence focus across the rename. The destination room hears only
// the name that arrived: sending it the source basename names a file that is
// not in that folder, and a UI keying off `name` to highlight or scroll to the
// new row would look for something that was never there.
//
// A rename inside one folder is one room, so it is announced once.
func emitMoved(storageID int64, srcDir, dstDir, srcClean, dstClean string) {
	emitChange(storageID, srcDir, realtime.ChangeEvent{
		Action:  "move",
		Name:    path.Base(srcClean),
		NewName: path.Base(dstClean),
	})
	if dstDir == srcDir {
		return
	}
	emitChange(storageID, dstDir, realtime.ChangeEvent{
		Action: "move",
		Name:   path.Base(dstClean),
	})
}

// Syncer performs the bookkeeping for one protocol.
type Syncer struct {
	Store db.Store
	// Index is optional; nil skips indexing.
	Index *search.Index
	// Thumbs is optional; nil skips thumbnail dispatch.
	Thumbs *thumb.Pipeline
	// Origin is the writehook origin for this protocol (writehook.OriginDAV,
	// OriginS3, …). It is what the audit trail reports.
	Origin string
	// Resolver lets a write read back what it left on the backend (size,
	// etag, mtime — storage.Landed) when it REPLACES a file. Optional: without
	// it an overwrite records an empty etag, which the next scan corrects.
	// What it must never do is keep the replaced file's etag.
	Resolver func(storageID int64) (storage.Driver, error)
}

// New builds a Syncer.
func New(store db.Store, index *search.Index, thumbs *thumb.Pipeline, origin string) *Syncer {
	return &Syncer{Store: store, Index: index, Thumbs: thumbs, Origin: origin}
}

// WithResolver sets Resolver and returns the Syncer, so a construction site
// stays one expression.
func (s *Syncer) WithResolver(r func(storageID int64) (storage.Driver, error)) *Syncer {
	s.Resolver = r
	return s
}

// landed is storage.Landed through this Syncer's Resolver. With no Resolver,
// or a driver that cannot be reached, it is the caller's size, an empty etag
// and now.
func (s *Syncer) landed(ctx context.Context, storageID int64, rel string, size int64) (int64, string, time.Time) {
	if s.Resolver != nil {
		if drv, err := s.Resolver(storageID); err == nil && drv != nil {
			return storage.Landed(ctx, drv, rel, size)
		}
	}
	return size, "", time.Now()
}

// NormalizePath canonicalises a path the way the shared pathkey.Hash key
// expects. The cache rows written here must collide with the ones the sync
// worker and the manager write, or the same file appears twice after the next
// sync run.
func NormalizePath(rel string) string {
	rel = strings.Trim(rel, "/")
	clean := path.Clean("/" + rel)
	return strings.TrimRight(clean, "/")
}

// ParentOf returns the directory part of a relative path ("" at the root).
func ParentOf(rel string) string {
	rel = NormalizePath(rel)
	i := strings.LastIndex(rel, "/")
	if i <= 0 {
		return ""
	}
	return rel[:i]
}

// Write upserts the node row for a written file, indexes it (which also
// triggers the content-extraction hook when enabled), dispatches a thumbnail
// and tells anyone watching the folder.
//
// It reports whether a row was actually written, so a caller with its own
// eventing (the AI surface) can tell a bookkeeping miss from a success.
func (s *Syncer) Write(ctx context.Context, st *model.Storage, rel string, size int64, mime string) bool {
	return s.write(ctx, st, rel, size, mime, false, true)
}

// WriteWithoutNotification performs every write side effect except the
// per-file event. Composite operations call it for their component files and
// emit one meaningful completion event after the whole operation succeeds.
func (s *Syncer) WriteWithoutNotification(ctx context.Context, st *model.Storage, rel string, size int64, mime string) bool {
	return s.write(ctx, st, rel, size, mime, false, false)
}

// WriteSaved is Write for a write that is one save inside an ONGOING editing
// session: identical bookkeeping, identical event, but the antivirus scan is
// scheduled through the debounced save window instead of run now
// (writehook.OnFileSaved).
//
// ⚠ It is not a "lighter" Write to reach for when scans feel expensive. The
// window trades a bounded stretch of the file sitting unscanned for collapsing
// a burst of saves into one pass, and that trade only pays when more saves are
// genuinely coming. A surface that writes a whole file once must call Write.
func (s *Syncer) WriteSaved(ctx context.Context, st *model.Storage, rel string, size int64, mime string) bool {
	return s.write(ctx, st, rel, size, mime, true, true)
}

func (s *Syncer) write(ctx context.Context, st *model.Storage, rel string, size int64, mime string, saved, announce bool) bool {
	defer s.recoverSync("write", st, rel)
	clean := NormalizePath(rel)
	// ⚠ Deferred so it fires on every path below, including the ones that give
	// up. The bytes are on the storage either way, so an explorer showing this
	// folder is already out of date; failing to write the row is a reason to
	// warn, not a reason to also stay silent.
	defer emitChange(st.ID, ParentOf(clean), realtime.ChangeEvent{
		Action: "upload", Name: path.Base(clean),
	})
	node, kind, ok := s.WriteRows(ctx, st, rel, size, mime)
	if !ok {
		return false
	}
	if !announce {
		writehook.OnFileWrittenWithoutNotification(ctx, node)
		return true
	}
	if saved {
		writehook.OnFileSaved(ctx, st.ID, node, s.Origin, kind)
		return true
	}
	writehook.OnFileWritten(ctx, st.ID, node, s.Origin, kind)
	return true
}

// WriteRows is Write without the write hook or the change frame: the row,
// search index and thumbnail only, returning the node it recorded and whether
// the write created that row or replaced the bytes of one that was already
// there (writehook.Created / writehook.Replaced — the same `existing != nil`
// branch the row upsert turns on, not a second lookup).
//
// Separable for the same reason as TrashRows and DeleteRows — a caller that
// fires its own event needs the bookkeeping without a second one. The AI
// surface uses it to record a moved file whose source was never catalogued:
// that is still one move, so it must not also announce itself as a write.
func (s *Syncer) WriteRows(ctx context.Context, st *model.Storage, rel string, size int64, mime string) (*model.Node, writehook.WriteKind, bool) {
	clean := NormalizePath(rel)
	hash := pathkey.Hash(st.ID, clean)

	if existing, _ := s.Store.GetNodeByPath(ctx, st.ID, hash); existing != nil {
		// ⚠ What landed, not `existing.Etag`: that is the etag of the file
		// this write just replaced, and every consumer of the etag (content
		// search, client change detection, the scan) reads it as "unchanged".
		size, etag, mtime := s.landed(ctx, st.ID, rel, size)
		if err := s.Store.UpdateNodeMeta(ctx, existing.ID, size, mime, etag, mtime); err != nil {
			s.warn("node meta update", slog.String("path", clean), slog.String("err", err.Error()))
			return nil, writehook.Replaced, false
		}
		prev := existing.Size
		existing.PrevSize = &prev
		existing.Size = size
		existing.Mime = mime
		existing.Etag = etag
		existing.BackendMtime = &mtime
		s.IndexNode(ctx, existing)
		s.DispatchThumb(existing)
		return existing, writehook.Replaced, true
	}

	// A new file on a name a document of the same person's left for the
	// trash a moment ago is that document's next save (replacesave.go): it
	// takes its name back, and the write is recorded as a replacement.
	if doc, ok := s.writtenAsSave(ctx, st, rel, size, mime); ok {
		return doc, writehook.Replaced, true
	}
	// ⚠ What landed for a new row too, not the caller's number: a protocol
	// write's size is the one its client declared, and the row is what the
	// listing, the quota recount and the search index read. The replace branch
	// above has asked the storage since the etag fix; a new file kept the
	// declared size until 0.54.
	size, etag, mtime := s.landed(ctx, st.ID, rel, size)
	node, ok := s.createFileRow(ctx, st, clean, size, mime, etag, mtime)
	if !ok {
		// Somebody's rename brought a row to the name since it was asked for:
		// the bytes there now are that row's.
		if there, _ := s.Store.GetNodeByPath(ctx, st.ID, hash); there != nil {
			return s.WriteRows(ctx, st, rel, size, mime)
		}
		return nil, writehook.Created, false
	}
	s.IndexNode(ctx, node)
	s.DispatchThumb(node)
	return node, writehook.Created, true
}

// createFileRow records a new file at clean: its folders' rows, then its own.
func (s *Syncer) createFileRow(ctx context.Context, st *model.Storage, clean string, size int64, mime, etag string, mtime time.Time) (*model.Node, bool) {
	parentID, err := s.EnsureDirChain(ctx, st, ParentOf(clean))
	if err != nil {
		s.warn("parent chain", slog.String("path", clean), slog.String("err", err.Error()))
		return nil, false
	}
	node, err := s.Store.CreateNode(ctx, &model.Node{
		StorageID:    st.ID,
		ParentID:     parentID,
		Name:         path.Base(clean),
		Path:         clean,
		PathHash:     pathkey.Hash(st.ID, clean),
		StorageKey:   clean,
		Type:         model.NodeTypeFile,
		Size:         size,
		Mime:         mime,
		Etag:         etag,
		BackendMtime: &mtime,
		SyncState:    model.SyncStateSynced,
	})
	if err != nil || node == nil {
		if err != nil {
			s.warn("node create", slog.String("path", clean), slog.String("err", err.Error()))
		}
		return nil, false
	}
	return node, true
}

// Touch records a new modification time for a file whose BYTES did not change.
//
// It is deliberately not Write: a client setting an mtime (rclone does it after
// every upload it thinks needs it) has changed no content, so re-indexing the
// file and re-cutting its thumbnail would be pure cost — a thousand-file sync
// would do a thousand of each for nothing. Nothing is created either; if the
// row is not there yet, the write that will create it is the one that carries
// the truth.
//
// The context says whether the file's digest is still good for the new time
// (SetMtime, which is what a surface calls).
func (s *Syncer) Touch(ctx context.Context, st *model.Storage, rel string, mtime time.Time) {
	defer s.recoverSync("touch", st, rel)
	clean := NormalizePath(rel)
	node, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, clean))
	if node == nil {
		return
	}
	if err := s.Store.UpdateNodeMeta(ctx, node.ID, node.Size, node.Mime, node.Etag, mtime); err != nil {
		s.warn("node touch", slog.String("path", clean), slog.String("err", err.Error()))
	}
}

// FolderMade is Mkdir for a folder somebody asked for by name (WebDAV MKCOL,
// SFTP/FTP/NFS mkdir, an S3 folder marker, the agent API's mkdir): the rows,
// and the file activity log's row for the operation. The folders a copy, an
// extraction or an upload makes on the way are Mkdir's: they are part of
// that operation's one row.
func (s *Syncer) FolderMade(ctx context.Context, st *model.Storage, rel string) {
	writehook.OnFolderCreated(ctx, st.ID, NormalizePath(rel), s.Origin)
	s.Mkdir(ctx, st, rel)
}

// Mkdir upserts the dir node chain for a created collection.
func (s *Syncer) Mkdir(ctx context.Context, st *model.Storage, rel string) {
	defer s.recoverSync("mkdir", st, rel)
	if _, err := s.EnsureDirChain(ctx, st, NormalizePath(rel)); err != nil {
		s.warn("mkdir sync", slog.String("path", rel), slog.String("err", err.Error()))
	}
}

// Trash retags the node row to its `.filex-trash/` location (original path
// preserved in storage_key) and soft-deletes it.
//
// Directories drag their cached subtree along inside SoftDeleteAndRetag; the
// subtree is collected UP FRONT (children are still live) so every affected
// row can be dropped from the search index afterwards.
func (s *Syncer) Trash(ctx context.Context, st *model.Storage, rel, trashRel string) {
	defer s.recoverSync("trash", st, rel)
	clean := NormalizePath(rel)
	// ⚠ Deferred, so it fires on EVERY path below. The caller has already
	// moved the bytes into the trash; whether we then found a row to retag is
	// our bookkeeping problem, not something a viewer's stale listing should
	// depend on. Name lets the hub clear a presence focus on the gone file.
	defer emitChange(st.ID, ParentOf(clean), realtime.ChangeEvent{
		Action: "delete", Name: path.Base(clean),
	})
	if name, ok := s.TrashRows(ctx, st, rel, trashRel); ok {
		writehook.OnFileTrashed(ctx, st.ID, clean, name, NormalizePath(trashRel), s.Origin)
	}
}

// TrashRows is Trash without the write hook or the change frame: the row and
// index half only, reporting the trashed node's name and whether anything was
// found to retag.
//
// It is exported because the AI/MCP surface (internal/api/handlers/ai_ops.go)
// needs exactly this bookkeeping but fires its own OnFileTrashed with its own
// origin — and used to hand-roll a version of it that forgot the index
// entirely, so an agent-deleted file stayed findable by search. Sharing the
// mechanics and leaving the eventing to the caller is what keeps the two from
// drifting again.
func (s *Syncer) TrashRows(ctx context.Context, st *model.Storage, rel, trashRel string) (string, bool) {
	clean := NormalizePath(rel)
	node, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, clean))
	if node == nil {
		// No row to retag, but the bytes are in the trash: the apps' records
		// go there with them (SoftDeleteAndRetag carries them for an item
		// with a row), or the next item made here would answer with them
		// (task #425).
		s.AppStateIntoTrash(ctx, st, clean, trashRel)
		return "", false
	}
	subtree := s.CollectSubtree(ctx, st.ID, node)
	trashClean := NormalizePath(trashRel)
	if err := s.Store.SoftDeleteAndRetag(ctx, node.ID, trashClean,
		pathkey.Hash(st.ID, trashClean), clean); err != nil {
		s.warn("node trash", slog.Int64("id", node.ID), slog.String("err", err.Error()))
		return "", false
	}
	for _, n := range subtree {
		s.RemoveFromIndex(ctx, n.ID)
	}
	// The delete that ends a save by replacement puts the document back
	// where its new copy stands (replacesave.go); any other is one more step
	// a save may still be made of.
	if node.Type == model.NodeTypeFile && !s.trashedAsSave(ctx, st, node, clean, trashClean) {
		s.note(ctx, st, stepTrashed, node.ID, clean, trashClean)
	}
	return node.Name, true
}

// Delete drops the node row (and, for directories, every cached descendant)
// and removes them from the search index.
//
// This is the path taken when the bytes are gone for good — either the driver
// could not trash them, or there was nothing at the path to begin with. The
// rows are HARD deleted on purpose: a soft delete would park them in the trash
// listing with a Restore button behind which no bytes exist, which reads to the
// user as data loss with a broken recovery rather than an honest deletion.
//
// ⚠ Children are removed before their parent: nodes.parent_id cascades, so
// deleting the folder row first would drop the child rows before they could be
// dropped from the search index, leaving them searchable forever.
func (s *Syncer) Delete(ctx context.Context, st *model.Storage, rel string) {
	defer s.recoverSync("delete", st, rel)
	clean := NormalizePath(rel)
	// Deferred for the same reason as Trash: the bytes are already gone, so
	// every open listing of this folder is already wrong.
	defer emitChange(st.ID, ParentOf(clean), realtime.ChangeEvent{
		Action: "delete", Name: path.Base(clean),
	})
	if name, ok := s.DeleteRows(ctx, st, rel); ok {
		writehook.OnFileDeleted(ctx, st.ID, clean, name, s.Origin)
	}
}

// DeleteRows is Delete without the write hook or the change frame — see
// TrashRows for why the halves are separable.
//
// It is filex's one answer to "these bytes are gone for good, drop the rows":
// the protocol servers' deletes, the explorer's delete of an item already gone
// or on a storage that keeps no trash (vfDelete), the AI/MCP tools' and the
// operations queue's (Manager.SyncHardDelete) all end here, so none of them
// can release less than the others. Every row goes on its own, deepest first,
// through the accounting store (each file's bytes leave its owner's quota) -
// never a folder row alone, whose parent_id cascade would take its contents
// and release nothing.
//
// ⚠⚠ The grants at rel and below go too (GrantsPurged, task #403), whether or
// not the catalogue had a row: a grant names a path, and one left there is a
// grant on the next item made under that name. A delete that found the item
// already gone ends here as well: the person asked for it gone, and its rows,
// shares and comments go the same way. A move to another storage drops its
// source's rows with DeleteRowsKeepGrants or after GrantsLeave, so the audit
// log says where the grants went. Only filex's own deletes come here; a scan
// that finds an item gone does not (internal/sync), and its grants stay. The
// apps' per-file records at rel and below go the same way, by the same rule
// (AppStatePurged, task #425).
//
// Also dropped, with the folder (issue #104):
//
//   - rows an earlier version soft-deleted where they stood below it
//     (vanished): they still name it as their parent and still count against
//     their owner's quota, and the cascade would take them silently;
//   - each file's snapshots under `.versions/<id>/`, when the Syncer has a
//     Resolver: their rows cascade with the file's, and nothing would ever
//     reach the bytes again.
func (s *Syncer) DeleteRows(ctx context.Context, st *model.Storage, rel string) (string, bool) {
	name, ok := s.dropRows(ctx, st, rel)
	s.GrantsPurged(ctx, st, rel)
	s.AppStatePurged(ctx, st, rel)
	return name, ok
}

// DeleteRowsKeepGrants is DeleteRows that leaves the grants and the apps'
// per-file records: for the source of a move to another storage
// (aiOps.moveAcross), whose rows go before its bytes, whose grants
// GrantsLeave removes and whose records AppStateLeave carries to the
// destination once the bytes are gone.
func (s *Syncer) DeleteRowsKeepGrants(ctx context.Context, st *model.Storage, rel string) (string, bool) {
	return s.dropRows(ctx, st, rel)
}

// dropRows is DeleteRows' rows.
func (s *Syncer) dropRows(ctx context.Context, st *model.Storage, rel string) (string, bool) {
	clean := NormalizePath(rel)
	node, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, clean))
	if node == nil {
		return "", false
	}
	rows := s.CollectSubtree(ctx, st.ID, node)
	if node.Type == model.NodeTypeDirectory {
		if under, err := s.Store.ListNodesUnder(ctx, st.ID, node.Path, true); err == nil {
			for _, c := range under {
				if trash.Vanished(c) {
					rows = append(rows, c)
				}
			}
		}
	}
	// Deepest first, so no row is ever taken by its parent's cascade.
	sort.SliceStable(rows, func(i, j int) bool { return depth(rows[i].Path) > depth(rows[j].Path) })
	var drv storage.Driver
	if s.Resolver != nil {
		drv, _ = s.Resolver(st.ID)
	}
	seen := map[int64]bool{}
	for _, n := range rows {
		if seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		var history []string
		if n.Type == model.NodeTypeFile && drv != nil {
			history = versioning.LetGo(ctx, s.Store, n)
		}
		if err := s.Store.HardDeleteNode(ctx, n.ID); err != nil {
			s.warn("node delete", slog.Int64("id", n.ID), slog.String("err", err.Error()))
			continue
		}
		s.RemoveFromIndex(ctx, n.ID)
		versioning.Forget(ctx, s.Store, drv, n.ID, history)
	}
	return node.Name, true
}

// depth is how many segments deep p is, in either spelling a row carries.
func depth(p string) int { return strings.Count(strings.Trim(p, "/"), "/") }

// Move re-homes the node row (and cached descendants) to the new path and
// re-indexes each. A stale FILE row holding the destination is dropped (its
// bytes are the ones this move just replaced — see ReclaimDestination); a row
// that still cannot be re-homed is left live where it is for the next sync
// walk.
func (s *Syncer) Move(ctx context.Context, st *model.Storage, srcRel, dstRel string) {
	defer s.recoverSync("move", st, srcRel)
	srcClean := NormalizePath(srcRel)
	dstClean := NormalizePath(dstRel)
	// Both ends, on every path below: the item left one folder and arrived in
	// another, and someone may be watching either. A rename inside one folder
	// is the same room twice, so it is announced once. Deferred because the
	// bytes have already moved — an early return here is a bookkeeping miss,
	// not a reason to leave two listings stale.
	srcDir, dstDir := ParentOf(srcClean), ParentOf(dstClean)
	defer func() { emitMoved(st.ID, srcDir, dstDir, srcClean, dstClean) }()
	if s.MoveRows(ctx, st, srcRel, dstRel) {
		writehook.OnFileMoved(ctx, st.ID, srcClean, dstClean, path.Base(dstClean), s.Origin)
	}
}

// MoveRows is Move without the write hook or the change frames: it re-homes
// the cached subtree and re-indexes every row, and reports whether the top
// node itself landed at the destination.
//
// ⚠ The SUBTREE is the point. A folder move that re-homes only its own row
// leaves every descendant row — and every descendant search-index entry —
// pointing at a path with nothing behind it, and nothing later notices,
// because the paths still look plausible. The AI/MCP surface did exactly that
// until it was pointed here.
//
// ⚠⚠ The grants move FIRST, and whatever the rows do (task #403): a grant
// names a path, the bytes are already at dstRel, and a folder nobody has
// browsed has no row to move. A grant left on srcRel is a grant on whatever
// takes the old name next (grants.go). The apps' per-file records move with
// them, for the same reason (task #425, appstate.go).
func (s *Syncer) MoveRows(ctx context.Context, st *model.Storage, srcRel, dstRel string) bool {
	srcClean := NormalizePath(srcRel)
	dstClean := NormalizePath(dstRel)
	// A rename of a new copy over a document that Relocate found to be a
	// save keeps the document's row (replacesave.go).
	if s.savedByRename(ctx, st, srcClean, dstClean) {
		return true
	}
	// A save that ends just now may be giving a document its row back on this
	// name, and all that goes with it (adoptStanding): whichever comes second
	// sees what the first did. So the turn comes before anything moves.
	letGo := sync.OnceFunc(nameturn.Rows.Wait(st.ID, srcClean, dstClean))
	defer letGo()
	s.moveGrants(ctx, st, srcClean, dstClean)
	s.moveAppState(ctx, st, srcClean, dstClean)
	node, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, srcClean))
	if node == nil {
		return false
	}
	parentID, err := s.EnsureDirChain(ctx, st, ParentOf(dstClean))
	if err != nil {
		s.warn("move parent chain", slog.String("path", dstClean), slog.String("err", err.Error()))
		return false
	}
	subtree := s.CollectSubtree(ctx, st.ID, node)
	for _, n := range subtree {
		newPath := dstClean
		if n.ID != node.ID {
			// ⚠ The prefix is trimmed off the NORMALIZED stored path.
			// CollectSubtree walks parent_id, so it reaches rows spelled however
			// their writer spelled them (EnsureDirChain stored "dav/davdir"
			// verbatim before it canonicalised, and no migration rewrites
			// `path`). On the raw spelling the trim was a no-op and the new
			// path came out as the destination with the whole old path glued
			// on. A row that is still not under the source is not re-homed:
			// concatenating anyway writes a doubled path, and the next sync
			// walk repairs a stale one.
			stored := NormalizePath(n.Path)
			suffix := strings.TrimPrefix(stored, srcClean)
			if len(suffix) == len(stored) || !strings.HasPrefix(suffix, "/") {
				s.warn("move skipped a descendant outside the source path",
					slog.Int64("id", n.ID), slog.String("from", srcClean), slog.String("node", n.Path))
				continue
			}
			newPath = dstClean + suffix
		}
		newHash := pathkey.Hash(st.ID, newPath)
		pid := n.ParentID
		if n.ID == node.ID {
			pid = parentID
		}
		err := s.Store.MoveNode(ctx, n.ID, pid, path.Base(newPath), newPath, newHash)
		// The one failure that is repairable, and the one that actually
		// happens: a stale row holding the destination against the live-only
		// path_hash index. Top row only — a descendant's destination is inside
		// the subtree being moved.
		if err != nil && n.ID == node.ID && s.ReclaimDestination(ctx, st.ID, newPath, n.ID) {
			err = s.Store.MoveNode(ctx, n.ID, pid, path.Base(newPath), newPath, newHash)
		}
		if err != nil {
			s.warn("move node",
				slog.Int64("id", n.ID),
				slog.String("from", n.Path),
				slog.String("to", newPath),
				slog.String("err", err.Error()))
			// ⚠ NOTHING is soft-deleted here, top row or descendant. Every
			// caller runs AFTER the bytes moved, so a soft-delete is not a
			// deletion: storage_key still names the path the bytes left, they
			// were never retagged into `.filex-trash`, and the row lands in the
			// trash listing behind a Restore that takes nothing back and reports
			// success. Nothing reaps it either — sync.reconcileTrash only looks
			// at LIVE rows under the trash prefix. A live row with a stale path
			// is wrong in a way the next sync walk can see and repair.
			if n.ID == node.ID {
				// And the pass STOPS: re-homing the descendants under a top
				// row that stayed at the source writes paths that claim a
				// folder which is not their parent.
				return false
			}
			continue
		}
		n.Path = newPath
		n.PathHash = newHash
		n.Name = path.Base(newPath)
		s.IndexNode(ctx, n)
	}
	letGo()
	if node.Path != dstClean {
		return false
	}
	s.renamedEtag(ctx, st, node)
	// A new copy renamed onto a name its document left for the trash a
	// moment ago ends a save (replacesave.go); any other file's move is one
	// more step a save may still be made of.
	if node.Type == model.NodeTypeFile && !s.arrivedAsSave(ctx, st, node, srcClean, dstClean) {
		s.note(ctx, st, stepMoved, node.ID, srcClean, dstClean)
	}
	return true
}

// ReclaimDestination drops a catalogue row that holds dstClean and so blocks
// the move of keepID into it, and reports whether it removed one.
//
// ⚠ Only correct because every caller runs AFTER the bytes have moved onto the
// destination. A row still claiming that path no longer describes what is
// there: either the storage's move replaced those bytes (WebDAV MOVE with
// `Overwrite: T`, an S3 copy+delete, a rename), or the row was stale to begin
// with. Leaving it made the re-home fail against the live-only unique index
// (migration 00032), and the moved file lost its identity — versions, shares
// and comments stayed on a row parked in the trash while its bytes answered
// under this one.
//
// HARD deleted, for the reason Delete gives: the bytes that row named are gone,
// and a soft delete would put it in the trash behind a Restore that delivers
// nothing. ⚠ A DIRECTORY row is left alone: nodes.parent_id cascades, so
// dropping a folder row would silently take its cached subtree with it.
func (s *Syncer) ReclaimDestination(ctx context.Context, storageID int64, dstClean string, keepID int64) bool {
	occupant, _ := s.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, dstClean))
	if occupant == nil || occupant.ID == keepID || occupant.Type == model.NodeTypeDirectory {
		return false
	}
	// Its snapshots' bytes go with it, as with every row dropped for good
	// (issue #104): their rows cascade with the node's, and nothing would
	// reach the bytes again.
	var drv storage.Driver
	if s.Resolver != nil {
		drv, _ = s.Resolver(storageID)
	}
	var history []string
	if drv != nil {
		history = versioning.LetGo(ctx, s.Store, occupant)
	}
	if err := s.Store.HardDeleteNode(ctx, occupant.ID); err != nil {
		s.warn("could not drop the stale row holding a move destination",
			slog.Int64("id", occupant.ID), slog.String("path", dstClean), slog.String("err", err.Error()))
		return false
	}
	s.RemoveFromIndex(ctx, occupant.ID)
	versioning.Forget(ctx, s.Store, drv, occupant.ID, history)
	return true
}

// EnsureDirChain walks rel segment by segment, creating any missing dir rows,
// and returns the leaf dir's node id (nil at storage root).
func (s *Syncer) EnsureDirChain(ctx context.Context, st *model.Storage, rel string) (*int64, error) {
	return s.ensureDirChain(ctx, st, rel, true)
}

// EnsureDirChainQuiet is EnsureDirChain without the "create" change frames.
//
// It is for a caller that records folders which were ALREADY on the storage —
// the lazy catalogue giving an opened folder, and the folders above it, their
// rows (internal/sync lazy.go). Nothing appeared in anybody's folder: the
// explorer was already showing it from the disk listing, and a desktop mirror
// told "create" for every catalogued ancestor would re-list its way up the
// tree for nothing. The rows, the index and the unique-key race handling are
// exactly EnsureDirChain's.
func (s *Syncer) EnsureDirChainQuiet(ctx context.Context, st *model.Storage, rel string) (*int64, error) {
	return s.ensureDirChain(ctx, st, rel, false)
}

func (s *Syncer) ensureDirChain(ctx context.Context, st *model.Storage, rel string, announce bool) (*int64, error) {
	rel = NormalizePath(rel)
	if rel == "" {
		return nil, nil
	}
	var parent *int64
	built := ""
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" {
			continue
		}
		if built == "" {
			built = seg
		} else {
			built += "/" + seg
		}
		// ⚠ Store the CANONICAL spelling. pathkey.Hash normalizes internally,
		// so a row written as "dav/davdir" still keys and dedupes correctly and
		// the bug hides: it surfaces only in the stored string, where
		// /api/files/search then returns "dav/davdir" for a protocol-made
		// folder next to "/dav/httpdir" for an HTTP-made one. Move is the sharp
		// edge — it re-homes descendants with
		// `dstClean + strings.TrimPrefix(n.Path, srcClean)`, and an unslashed
		// n.Path matches no canonical srcClean prefix, so the trim is a no-op
		// and the new path comes out doubled.
		clean := NormalizePath(built)
		hash := pathkey.Hash(st.ID, clean)
		if existing, _ := s.Store.GetNodeByPath(ctx, st.ID, hash); existing != nil {
			id := existing.ID
			parent = &id
			continue
		}
		node, err := s.Store.CreateNode(ctx, &model.Node{
			StorageID:  st.ID,
			ParentID:   parent,
			Name:       seg,
			Path:       clean,
			PathHash:   hash,
			StorageKey: clean,
			Type:       model.NodeTypeDirectory,
			SyncState:  model.SyncStateSynced,
		})
		if err != nil || node == nil {
			// ⚠ Another writer may have created this very row between the
			// lookup above and the insert — the sync walk, a folder reconcile
			// of the lazy catalogue, a second protocol write into the same new
			// folder. The unique key refused ours; theirs is the row we
			// wanted, so carry on down the chain with it rather than failing
			// the write that only needed its parent to exist.
			if raced, _ := s.Store.GetNodeByPath(ctx, st.ID, hash); raced != nil && raced.Type == model.NodeTypeDirectory {
				id := raced.ID
				parent = &id
				continue
			}
			return nil, err
		}
		s.IndexNode(ctx, node)
		// A folder really did appear in the folder above it, whether the
		// client asked for it (MKCOL/mkdir) or it was implied by a write into
		// a path whose parents had no rows yet. Announcing from here means
		// Mkdir needs no emission of its own and cannot drift from Write's.
		if announce {
			emitChange(st.ID, ParentOf(built), realtime.ChangeEvent{
				Action: "create", Name: seg,
			})
		}
		id := node.ID
		parent = &id
	}
	return parent, nil
}

// CollectSubtree returns node plus every live cached descendant (DFS via
// ListNodesByParent). Directories only recurse; files are leaves.
func (s *Syncer) CollectSubtree(ctx context.Context, storageID int64, node *model.Node) []*model.Node {
	out := []*model.Node{node}
	if node.Type != model.NodeTypeDirectory {
		return out
	}
	var walk func(parentID int64, depth int)
	walk = func(parentID int64, depth int) {
		if depth > 64 {
			return
		}
		children, err := s.Store.ListNodesByParent(ctx, storageID, &parentID)
		if err != nil {
			return
		}
		for _, c := range children {
			if c.DeletedAt != nil {
				continue
			}
			out = append(out, c)
			if c.Type == model.NodeTypeDirectory {
				walk(c.ID, depth+1)
			}
		}
	}
	walk(node.ID, 0)
	return out
}

// IndexNode adds or updates a node in the search index.
func (s *Syncer) IndexNode(ctx context.Context, n *model.Node) {
	if s.Index == nil || n == nil {
		return
	}
	if err := s.Index.IndexNode(ctx, n); err != nil {
		slog.Debug(s.Origin+": index node", slog.Int64("id", n.ID), slog.String("err", err.Error()))
	}
}

// RemoveFromIndex drops a node from the search index.
func (s *Syncer) RemoveFromIndex(ctx context.Context, id int64) {
	if s.Index == nil {
		return
	}
	if err := s.Index.DeleteNode(ctx, id); err != nil {
		slog.Debug(s.Origin+": index delete", slog.Int64("id", id), slog.String("err", err.Error()))
	}
}

// DispatchThumb fires async thumbnail generation for a written file — the same
// behaviour manager/AI uploads get. A nil pipeline is a no-op.
func (s *Syncer) DispatchThumb(node *model.Node) {
	if s.Thumbs == nil || node == nil {
		return
	}
	origin := s.Origin
	go func(n *model.Node) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Warn(origin+": thumbnail panic", slog.Any("recover", rec))
			}
		}()
		tctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.Thumbs.GenerateThumb(tctx, n); err != nil && err != thumb.ErrSkipped {
			slog.Debug(origin+": thumbnail dispatch",
				slog.Int64("node", n.ID), slog.String("err", err.Error()))
		}
	}(node)
}

func (s *Syncer) warn(msg string, attrs ...any) {
	slog.Warn(s.Origin+": "+msg, attrs...)
}

// recoverSync keeps a panicking helper from killing the protocol reply.
//
// ⚠ It must be the DEFERRED function itself: recover() only works when called
// directly by a deferred call, so wrapping it one level deeper silently stops
// containing anything. Naming it `recover` would also shadow the builtin.
func (s *Syncer) recoverSync(op string, st *model.Storage, rel string) {
	if rec := recover(); rec != nil {
		slog.Warn(s.Origin+": sync panic",
			slog.String("op", op), slog.Int64("storage", st.ID),
			slog.String("path", rel), slog.Any("recover", rec))
	}
}
