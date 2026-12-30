package protocolsync

// Saving by replacement (GitHub #197, task #541).
//
// Excel, Word and PowerPoint never write into the document they have open.
// They write the new copy under a name of their own, move the document out of
// the way, move the new copy onto the document's name and delete the old one:
//
//	create FB12D600              (the new copy)
//	rename report.xlsx -> 70A59A43.tmp
//	rename FB12D600   -> report.xlsx
//	delete 70A59A43.tmp
//
// Every step is an ordinary request on its own, and filex recorded each one
// as what it looked like: a new file took the document's name and the
// document went to the trash under a name nobody recognises. Measured on
// 0.73.0 over `filex mount` and over rclone: after every save the document
// had a new row, so no version history at all, and its shares, comments, tags
// and star stayed behind on the row in the trash.
//
// The same save reaches filex in other shapes:
//
//   - rclone's file cache sends the move and the delete at once and uploads
//     the new copy straight to the document's name a few seconds later
//     (--vfs-write-back): rename P -> T, delete T, write P;
//   - a Linux editor, and Windows' ReplaceFile, over WebDAV: one MOVE of the
//     new copy onto the document with Overwrite: T, which the WebDAV library
//     carries out as "trash the document, then rename the copy";
//   - the same editor over SFTP, FTP or NFS: one rename that replaces the
//     document's bytes in place (Relocate, planOverwrite).
//
// Whatever the shape, the document keeps its row (and with it everything that
// hangs off its id), the bytes it had become its newest version, the new
// copy's row is dropped, and the trash holds nothing of it. One "modify" is
// recorded for the document, the same as a save written into it.
//
// # Recognising a save, and nothing else
//
// The steps are only taken for one save when every one of these holds:
//
//   - one person took them all (the actor of each request: auth.UserFrom, or
//     the actor a background surface names); steps with no actor are never
//     joined;
//   - within ReplaceWindow of each other, the time the new copy's own upload
//     took left out (UploadBegan): the document may have left its name up to
//     the window before that upload began;
//   - on one storage, through one catalogue (the journal is kept per store);
//   - files only: a folder is never a document's previous content;
//   - the document left its name by a rename that was then deleted, or by a
//     delete that a WebDAV MOVE or COPY made to replace it (Replacing); a
//     document the person simply deleted is not a save, even when a file of
//     the same name comes after it;
//   - the copy that takes the name is new: created by the same person within
//     the window. An existing file moved onto the name is a move, and the
//     document goes to the trash as before;
//   - the document is still in the trash at the key it was sent to;
//   - the server keeps versions (writehook.KeepsAsVersion): where it does
//     not, nothing here changes anything, and the save is recorded the way it
//     always was.
//
// Two real files whose names were swapped by three renames never meet this:
// nothing goes to the trash.
//
// # Why a journal in memory
//
// The catalogue records where a row is, not where it came from: once
// `report.xlsx` has been renamed `70A59A43.tmp`, nothing in its row says what
// it was called a second ago. The steps are seconds apart and only matter for
// ReplaceWindow, filex runs as one process (the row gate is in-process too,
// internal/rowgate), and a journal lost to a restart costs one save its merge,
// recorded the way it was before this existed. So it is a short list in
// memory, not a table.

import (
	"context"
	"log/slog"
	"path"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nameturn"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// ReplaceWindow is how far apart the steps of one save may be, an upload among
// them counted from where it began and not for as long as it takes (upload).
//
// Office takes its four steps within a second. rclone's file cache begins to
// upload the new copy after its write-back delay (5 s by default). It is short
// on purpose: the window is also how long after a person renamed and deleted a
// file a new file they put on its name is taken for its next save. Counted
// from the end of the upload, a document of a few hundred megabytes over an
// ordinary line was a new document at every save, its history in the trash.
var ReplaceWindow = 2 * time.Minute

// replaceKept is how long a step is remembered for an upload that is still
// running. What may be joined is ReplaceWindow's to say, not this.
const replaceKept = 24 * time.Hour

// replaceNow is the journal's clock.
var replaceNow = time.Now

// replaceStepsMax bounds one journal. Steps older than replaceKept go at every
// record; the bound is for a burst (a sync of thousands of files), where the
// oldest go first.
const replaceStepsMax = 4096

type stepKind uint8

const (
	stepCreated stepKind = iota + 1
	stepMoved
	stepTrashed
)

// step is one thing a person did to one file.
//
//   - created: a new file at `to` (born: its row's created_at, so a row id
//     reused by another catalogue is not taken for this one), whose upload
//     began at `began`;
//   - moved: from `from` to `to`;
//   - trashed: from `from` into the trash at `to`; replacing when a WebDAV
//     MOVE or COPY trashed it to put another file on its name.
type step struct {
	kind      stepKind
	node      int64
	born      time.Time
	from, to  string
	actor     int64
	at        time.Time
	began     time.Time
	replacing bool
}

type uploadBeganKey struct{}

// UploadBegan marks ctx as the write of a file whose upload began at t: when
// the client opened it, not when its last byte had come. A door that receives
// a file for as long as its client's line needs says so, and hands ctx to the
// write it ends in (Write, or the write hook).
func UploadBegan(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, uploadBeganKey{}, t)
}

func beganOf(ctx context.Context) time.Time {
	t, _ := ctx.Value(uploadBeganKey{}).(time.Time)
	return t
}

// upload is one new copy's arrival. The zero value is none.
type upload struct{ began, landed time.Time }

// since is the earliest moment a step of the save this upload belongs to may
// have been at. The upload has to have ended inside the window itself.
func (u upload) since(now time.Time) time.Time {
	from := now
	if !u.began.IsZero() && u.began.Before(now) && now.Sub(u.landed) <= ReplaceWindow {
		from = u.began
	}
	return from.Add(-ReplaceWindow)
}

// journalKey scopes the steps: one storage, in one catalogue. The catalogue
// is the store value the Syncer was built with; the creations come from the
// write hook, which has no store, and are kept under a nil one. Two test
// databases in one process give the same row ids to different files, and a
// step of one must never be read for the other.
type journalKey struct {
	store   any
	storage int64
}

var journal = struct {
	sync.Mutex
	steps map[journalKey][]step
}{steps: map[journalKey][]step{}}

func init() {
	writehook.ObserveWrites("protocolsync.replace-save", noteCreated)
}

// scopeOf is the journal's key for store: the store itself, when its type can
// be a map key (every catalogue filex builds is a pointer).
func scopeOf(store db.Store) (any, bool) {
	if store == nil || !reflect.TypeOf(store).Comparable() {
		return nil, false
	}
	return store, true
}

// actorOf is who is acting on ctx, as the audit log and the file activity log
// answer it: the authenticated user, else the actor a background surface
// named. 0 is nobody, and nobody's steps are never joined.
func actorOf(ctx context.Context) int64 {
	if u := auth.UserFrom(ctx); u != nil && u.ID > 0 {
		return u.ID
	}
	return quotastore.ExplicitActorFrom(ctx)
}

type replacingKey struct{}

// Replacing marks ctx as a request that replaces what is at its destination:
// a WebDAV MOVE or COPY, which the WebDAV library carries out by trashing
// the destination first. A file such a request sends to the trash is the one
// it is putting another on top of, not one the person deleted.
func Replacing(ctx context.Context) context.Context {
	return context.WithValue(ctx, replacingKey{}, true)
}

func isReplacing(ctx context.Context) bool {
	v, _ := ctx.Value(replacingKey{}).(bool)
	return v
}

// record appends one step, stamped now, and lets every journal forget what is
// older than replaceKept. The stamp is taken under the lock, so every journal
// is in time order (withSteps searches it).
func record(k journalKey, s step) {
	journal.Lock()
	defer journal.Unlock()
	s.at = replaceNow()
	cutoff := s.at.Add(-replaceKept)
	for key, steps := range journal.steps {
		i := 0
		for i < len(steps) && steps[i].at.Before(cutoff) {
			i++
		}
		if i == len(steps) {
			delete(journal.steps, key)
			continue
		}
		if i > 0 {
			journal.steps[key] = append([]step(nil), steps[i:]...)
		}
	}
	steps := append(journal.steps[k], s)
	if len(steps) > replaceStepsMax {
		// A quarter at once, so a burst does not copy the whole journal on
		// every step.
		steps = append([]step(nil), steps[len(steps)-replaceStepsMax*3/4:]...)
	}
	journal.steps[k] = steps
}

// withSteps runs f on k's steps inside the window (u.since), oldest first,
// under the journal's lock and without a copy: f must not keep the slice or
// call back into the journal. Steps are recorded in time order, so the window
// is a suffix.
func withSteps(k journalKey, u upload, f func(steps []step)) {
	journal.Lock()
	defer journal.Unlock()
	steps := journal.steps[k]
	cutoff := u.since(replaceNow())
	i := sort.Search(len(steps), func(i int) bool { return !steps[i].at.Before(cutoff) })
	f(steps[i:])
}

// lastMoveOf is node's latest move in k inside the window.
func lastMoveOf(k journalKey, u upload, node int64) (mv step, ok bool) {
	withSteps(k, u, func(steps []step) { mv, ok = lastMove(steps, node) })
	return mv, ok
}

// forgetReplaceSteps empties the journal (tests).
func forgetReplaceSteps() {
	journal.Lock()
	journal.steps = map[journalKey][]step{}
	journal.Unlock()
}

// noteCreated records a new file, from the write hook every surface's write
// ends in (writehook.ObserveWrites).
func noteCreated(ctx context.Context, storageID int64, node *model.Node, _ string, replaced bool) {
	if replaced || node == nil || node.ID == 0 || node.Type != model.NodeTypeFile {
		return
	}
	actor := actorOf(ctx)
	if actor <= 0 {
		return
	}
	record(journalKey{storage: storageID}, step{
		kind: stepCreated, node: node.ID, born: node.CreatedAt,
		to: NormalizePath(node.Path), actor: actor, began: beganOf(ctx),
	})
}

// note records a move or a trash of a file in this Syncer's catalogue.
func (s *Syncer) note(ctx context.Context, st *model.Storage, kind stepKind, node int64, from, to string) {
	scope, ok := scopeOf(s.Store)
	actor := actorOf(ctx)
	if !ok || actor <= 0 {
		return
	}
	record(journalKey{store: scope, storage: st.ID}, step{
		kind: kind, node: node, from: from, to: to, actor: actor,
		replacing: kind == stepTrashed && isReplacing(ctx),
	})
}

// lastMove is node's latest move among steps.
func lastMove(steps []step, node int64) (step, bool) {
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].kind == stepMoved && steps[i].node == node {
			return steps[i], true
		}
	}
	return step{}, false
}

// createdAt reports whether n was created at rel by actor inside the window,
// and the upload it came by.
func createdAt(st *model.Storage, n *model.Node, rel string, actor int64) (u upload, found bool) {
	withSteps(journalKey{storage: st.ID}, upload{}, func(steps []step) {
		for i := len(steps) - 1; i >= 0; i-- {
			s := steps[i]
			if s.kind != stepCreated || s.node != n.ID || s.to != rel || s.actor != actor {
				continue
			}
			if !s.born.IsZero() && !n.CreatedAt.IsZero() && !s.born.Equal(n.CreatedAt) {
				continue
			}
			u, found = upload{began: s.began, landed: s.at}, true
			return
		}
	})
	return u, found
}

// newAt reports whether n, standing at rel, is a file actor made inside the
// window: created there, or created elsewhere and moved there by them. u is the
// upload it came by.
func (s *Syncer) newAt(st *model.Storage, n *model.Node, rel string, actor int64) (u upload, ok bool) {
	if n == nil || n.Type != model.NodeTypeFile || n.TransferState == model.TransferStateStaged {
		return upload{}, false
	}
	if u, ok := createdAt(st, n, rel, actor); ok {
		return u, true
	}
	scope, ok := scopeOf(s.Store)
	if !ok {
		return upload{}, false
	}
	mv, ok := lastMoveOf(journalKey{store: scope, storage: st.ID}, upload{}, n.ID)
	if !ok || mv.to != rel || mv.actor != actor {
		return upload{}, false
	}
	return createdAt(st, n, mv.from, actor)
}

// departure is a document that left rel by actor's hand inside the window of u,
// the upload of what is there now, and
// went to the trash: renamed away and then deleted, or trashed by a request
// that replaced it. It answers the trash step (from: where it was trashed
// from, to: its trash key).
func (s *Syncer) departure(st *model.Storage, rel string, u upload, actor, except int64) (found step, ok bool) {
	scope, scoped := scopeOf(s.Store)
	if !scoped {
		return step{}, false
	}
	withSteps(journalKey{store: scope, storage: st.ID}, u, func(steps []step) {
		for i := len(steps) - 1; i >= 0; i-- {
			t := steps[i]
			if t.kind != stepTrashed || t.actor != actor || t.node == except {
				continue
			}
			if t.from == rel {
				if t.replacing {
					found, ok = t, true
					return
				}
				continue
			}
			if mv, moved := lastMove(steps[:i], t.node); moved && mv.from == rel && mv.to == t.from && mv.actor == actor {
				found, ok = t, true
				return
			}
		}
	})
	return found, ok
}

// inTrash is the document a departure step names, when it is still in the
// trash where that step put it.
func (s *Syncer) inTrash(ctx context.Context, t step) *model.Node {
	old, err := s.Store.GetNode(ctx, t.node)
	if err != nil || old == nil || old.DeletedAt == nil || old.Type != model.NodeTypeFile {
		return nil
	}
	if NormalizePath(old.Path) != t.to || NormalizePath(old.StorageKey) != t.from {
		return nil
	}
	return old
}

// landedMeta is what the document's row says once it holds the new copy.
type landedMeta struct {
	size  int64
	etag  string
	mtime time.Time
	sha   string
	mime  string
}

// metaOf is the new copy's metadata, now at rel: what the storage answers
// when the Syncer can ask it, the copy's own row otherwise.
func (s *Syncer) metaOf(ctx context.Context, st *model.Storage, rel string, n *model.Node) landedMeta {
	m := landedMeta{size: n.Size, etag: n.Etag, sha: n.SHA256, mime: n.Mime, mtime: replaceNow()}
	if n.BackendMtime != nil {
		m.mtime = *n.BackendMtime
	}
	if s.Resolver != nil {
		size, etag, mtime := s.landed(ctx, st.ID, strings.TrimPrefix(rel, "/"), n.Size)
		if size != n.Size {
			m.sha = ""
		}
		m.size, m.etag, m.mtime = size, etag, mtime
	}
	return m
}

// trashedAsSave is the delete that ends a save (Office's shape): old has just
// gone to the trash from `from`, where a rename by the same person had put it
// a moment ago, and a new copy of theirs stands where it was renamed from.
// It reports whether old took that name back.
func (s *Syncer) trashedAsSave(ctx context.Context, st *model.Storage, old *model.Node, from, key string) bool {
	actor := actorOf(ctx)
	scope, ok := scopeOf(s.Store)
	if actor <= 0 || !ok || old.Type != model.NodeTypeFile || !writehook.KeepsAsVersion() {
		return false
	}
	// The move is looked for as far back as steps are kept: how long ago it
	// may have been is known once the new copy's upload is.
	k := journalKey{store: scope, storage: st.ID}
	mv, ok := lastMoveOf(k, upload{began: time.Unix(1, 0), landed: replaceNow()}, old.ID)
	if !ok || mv.to != from || mv.actor != actor {
		return false
	}
	home := mv.from
	copyNode, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, home))
	if copyNode == nil || copyNode.ID == old.ID {
		return false
	}
	u, ok := s.newAt(st, copyNode, home, actor)
	if !ok || mv.at.Before(u.since(replaceNow())) {
		return false
	}
	trashed := s.inTrash(ctx, step{node: old.ID, from: from, to: key})
	if trashed == nil {
		return false
	}
	doc, ok := s.adoptStanding(ctx, st, trashed, home, copyNode)
	if !ok {
		return false
	}
	s.announceSave(ctx, st, doc)
	return true
}

// arrivedAsSave is the rename that ends a save (rclone's or a WebDAV MOVE
// with Overwrite: T): n, a new copy, has just been renamed from src onto dst,
// a name a document of the same person's left for the trash a moment ago. It
// reports whether the document took the name back.
func (s *Syncer) arrivedAsSave(ctx context.Context, st *model.Storage, n *model.Node, src, dst string) bool {
	actor := actorOf(ctx)
	if actor <= 0 || !writehook.KeepsAsVersion() {
		return false
	}
	u, ok := s.newAt(st, n, src, actor)
	if !ok {
		return false
	}
	t, ok := s.departure(st, dst, u, actor, n.ID)
	if !ok {
		return false
	}
	old := s.inTrash(ctx, t)
	if old == nil {
		return false
	}
	doc, ok := s.adoptStanding(ctx, st, old, dst, n)
	if !ok {
		return false
	}
	s.announceSave(ctx, st, doc)
	return true
}

// writtenAsSave is the write that ends a save (rclone's file cache): a new
// file is being recorded at dst, a name a document of the same person's left
// for the trash a moment ago. It answers the document, back at dst with the
// new bytes, or false: the caller then records a new file as before. The
// caller announces the write.
func (s *Syncer) writtenAsSave(ctx context.Context, st *model.Storage, rel string, size int64, mime string) (*model.Node, bool) {
	actor := actorOf(ctx)
	if actor <= 0 || !writehook.KeepsAsVersion() {
		return nil, false
	}
	dst := NormalizePath(rel)
	t, ok := s.departure(st, dst, upload{began: beganOf(ctx), landed: replaceNow()}, actor, 0)
	if !ok {
		return nil, false
	}
	// The name is asked about again once it is held (nameturn.Rows): somebody
	// else's rename may be bringing its row to it, and the document is asked
	// for under it too, because a second write that ends the same save takes
	// it back only once.
	defer nameturn.Rows.Wait(st.ID, dst)()
	if there, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, dst)); there != nil {
		return nil, false
	}
	old := s.inTrash(ctx, t)
	if old == nil {
		return nil, false
	}
	size, etag, mtime := s.landed(ctx, st.ID, rel, size)
	return s.adoptFromTrash(ctx, st, old, dst, nil, landedMeta{size: size, etag: etag, mtime: mtime, mime: mime, sha: db.WrittenDigest(ctx, dst, size)})
}

// adoptStanding is adoptFromTrash for a new copy that has a row at dst. The
// copy may be leaving that name at this very moment, by somebody else's rename:
// its row is asked for again with the name held, so the document's row never
// lands on a name the rename has already emptied (nameturn.Rows).
func (s *Syncer) adoptStanding(ctx context.Context, st *model.Storage, old *model.Node, dst string, copyNode *model.Node) (*model.Node, bool) {
	defer nameturn.Rows.Wait(st.ID, dst)()
	now, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, dst))
	if now == nil || now.ID != copyNode.ID {
		return nil, false
	}
	return s.adoptFromTrash(ctx, st, old, dst, now, s.metaOf(ctx, st, dst, now))
}

// adoptFromTrash gives the document old, in the trash, its name dst back with
// the new copy's bytes: the bytes old had become its newest version, the new
// copy's row (copyNode; nil when there is none yet) is dropped, and old's
// grants and the apps' records come back from the trash with it.
//
// The copy's row goes first, so the name is free for old, and so that a
// version that cannot be kept changes nothing that cannot be put back: the
// copy is catalogued again (recatalogue) and old stays in the trash, whole.
func (s *Syncer) adoptFromTrash(ctx context.Context, st *model.Storage, old *model.Node, dst string, copyNode *model.Node, m landedMeta) (*model.Node, bool) {
	key := NormalizePath(old.Path)
	if copyNode != nil && !s.dropRow(ctx, st, copyNode) {
		return nil, false
	}
	if err := writehook.KeepAsVersion(ctx, st.ID, old, key); err != nil {
		s.warn("a save by replacement could not keep the document's previous content as a version; recorded as a new file",
			slog.Int64("node", old.ID), slog.String("path", dst), slog.String("err", err.Error()))
		s.recatalogue(ctx, st, dst, m)
		return nil, false
	}
	parentID, err := s.EnsureDirChain(ctx, st, ParentOf(dst))
	if err == nil {
		err = s.Store.RestoreNodeAt(ctx, old.ID, parentID, dst)
	}
	if err != nil {
		// The previous content is safe as the version just kept; the row
		// stays in the trash and the new copy is catalogued as a new file.
		s.warn("a document saved by replacement could not take its name back; its previous content is its newest version",
			slog.Int64("node", old.ID), slog.String("path", dst), slog.String("err", err.Error()))
		s.recatalogue(ctx, st, dst, m)
		return nil, false
	}
	mime := old.Mime
	if mime == "" {
		mime = m.mime
	}
	if err := s.Store.UpdateNodeMeta(db.WithNodeDigest(ctx, m.sha), old.ID, m.size, mime, m.etag, m.mtime); err != nil {
		s.warn("node meta update after a save by replacement",
			slog.Int64("node", old.ID), slog.String("path", dst), slog.String("err", err.Error()))
	}
	s.grantsBackFrom(ctx, st, key, dst)
	// The editing session went with the rename that began this save, and comes
	// back with the document. The bytes are new to it: its next save finds the
	// file changed.
	if from := NormalizePath(old.StorageKey); from != dst {
		s.tellMoved(ctx, st.ID, from, st.ID, dst)
	}
	doc, err := s.Store.GetNode(ctx, old.ID)
	if err != nil || doc == nil {
		return nil, false
	}
	prev := old.Size
	doc.PrevSize = &prev
	s.IndexNode(ctx, doc)
	s.DispatchThumb(doc)
	return doc, true
}

// adoptInPlace is a rename of a new copy over a document (SFTP, FTP, NFS:
// planOverwrite took the document's snapshot before the bytes moved): the
// document keeps its row with the copy's bytes, and the copy's row goes.
func (s *Syncer) adoptInPlace(ctx context.Context, st *model.Storage, srcClean, dstClean string, copyNode, doc *model.Node) bool {
	m := s.metaOf(ctx, st, dstClean, copyNode)
	if !s.dropRow(ctx, st, copyNode) {
		return false
	}
	// The copy's own grants and the apps' records about it go with its row:
	// the name they were given on is gone, and nothing it had is the
	// document's.
	s.GrantsPurged(ctx, st, srcClean)
	s.AppStatePurged(ctx, st, srcClean)
	mime := doc.Mime
	if mime == "" {
		mime = m.mime
	}
	if err := s.Store.UpdateNodeMeta(db.WithNodeDigest(ctx, m.sha), doc.ID, m.size, mime, m.etag, m.mtime); err != nil {
		s.warn("node meta update after a save by rename",
			slog.Int64("node", doc.ID), slog.String("path", dstClean), slog.String("err", err.Error()))
	}
	saved, err := s.Store.GetNode(ctx, doc.ID)
	if err != nil || saved == nil {
		return false
	}
	prev := doc.Size
	saved.PrevSize = &prev
	s.IndexNode(ctx, saved)
	s.DispatchThumb(saved)
	s.announceSave(ctx, st, saved)
	return true
}

type overwritePlanKey struct{}

// overwritePlan is a rename over a document that planOverwrite found to be a
// save: MoveRows keeps the document's row instead of the copy's.
type overwritePlan struct {
	storage  int64
	src, dst string
	copyID   int64
	docID    int64
}

// planOverwrite is asked by Relocate before the bytes move. A rename of a new
// copy (newAt) onto a document's name by the same person is the save of a
// program that writes a temporary file and renames it over the document (a
// Linux editor over SFTP, rclone): the bytes are replaced in place, so the
// document's snapshot is taken now, through the same guard a write over it
// takes (writehook.BeforeOverwrite), and its refusal refuses the rename. The
// answer carries the plan for MoveRows.
func (s *Syncer) planOverwrite(ctx context.Context, st *model.Storage, srcRel, dstRel string) (context.Context, error) {
	actor := actorOf(ctx)
	srcClean, dstClean := NormalizePath(srcRel), NormalizePath(dstRel)
	if actor <= 0 || srcClean == dstClean || s.Store == nil {
		return ctx, nil
	}
	doc, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, dstClean))
	if doc == nil || doc.Type != model.NodeTypeFile || doc.TransferState == model.TransferStateStaged {
		return ctx, nil
	}
	copyNode, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, srcClean))
	if copyNode == nil || copyNode.ID == doc.ID {
		return ctx, nil
	}
	if _, isNew := s.newAt(st, copyNode, srcClean, actor); !isNew {
		return ctx, nil
	}
	if err := writehook.BeforeOverwrite(ctx, st.ID, dstClean); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, overwritePlanKey{}, overwritePlan{
		storage: st.ID, src: srcClean, dst: dstClean, copyID: copyNode.ID, docID: doc.ID,
	}), nil
}

// savedByRename carries out ctx's overwrite plan when it is for this move,
// and reports whether it did.
func (s *Syncer) savedByRename(ctx context.Context, st *model.Storage, srcClean, dstClean string) bool {
	plan, ok := ctx.Value(overwritePlanKey{}).(overwritePlan)
	if !ok || plan.storage != st.ID || plan.src != srcClean || plan.dst != dstClean {
		return false
	}
	copyNode, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, srcClean))
	doc, _ := s.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, dstClean))
	if copyNode == nil || doc == nil || copyNode.ID != plan.copyID || doc.ID != plan.docID {
		return false
	}
	return s.adoptInPlace(ctx, st, srcClean, dstClean, copyNode, doc)
}

// announceSave tells everyone the document was written: one "modify" in the
// file activity log, the write event, the antivirus scan, and the folder's
// open listings.
func (s *Syncer) announceSave(ctx context.Context, st *model.Storage, doc *model.Node) {
	writehook.OnFileWritten(ctx, st.ID, doc, s.Origin, writehook.Replaced,
		map[string]any{"saved_by_replacement": true})
	clean := NormalizePath(doc.Path)
	emitChange(st.ID, ParentOf(clean), realtime.ChangeEvent{Action: "upload", Name: path.Base(clean)})
}

// dropRow removes one file's row for good: its index entry, and its own
// versions' bytes (a new copy has none, but a row is never dropped without
// them: issue #104).
func (s *Syncer) dropRow(ctx context.Context, st *model.Storage, n *model.Node) bool {
	var drv storage.Driver
	if s.Resolver != nil {
		drv, _ = s.Resolver(st.ID)
	}
	var history []string
	if drv != nil {
		history = versioning.Keys(ctx, s.Store, n.ID)
	}
	if err := s.Store.HardDeleteNode(ctx, n.ID); err != nil {
		s.warn("could not drop the row of a save's new copy",
			slog.Int64("id", n.ID), slog.String("path", n.Path), slog.String("err", err.Error()))
		return false
	}
	s.RemoveFromIndex(ctx, n.ID)
	versioning.Forget(ctx, s.Store, drv, n.ID, history)
	return true
}

// recatalogue records the bytes at dst as a new file again, when a save could
// not be joined after the copy's row was dropped.
func (s *Syncer) recatalogue(ctx context.Context, st *model.Storage, dst string, m landedMeta) {
	if n, ok := s.createFileRow(db.WithWrittenDigest(ctx, dst, m.size, m.sha), st, dst, m.size, m.mime, m.etag, m.mtime); ok {
		s.IndexNode(ctx, n)
	}
}

// grantsBackFrom brings the grants and the apps' records the document took
// into the trash (at key) back to dst, the way a restore does
// (trash.Service.Restore).
func (s *Syncer) grantsBackFrom(ctx context.Context, st *model.Storage, key, dst string) {
	res, err := s.Store.RestoreFileGrants(ctx, st.ID, key, dst, false)
	if err != nil {
		s.warn("the grants did not come back with a document saved by replacement",
			slog.String("from", key), slog.String("to", dst), slog.String("err", err.Error()))
	} else {
		for _, g := range res.Replaced {
			s.auditGrantGone(ctx, g, map[string]any{
				"reason": "replaced_by_restored_grant",
				"to":     db.GrantRel(dst),
			})
		}
	}
	if _, err := s.Store.MoveAppPluginState(ctx, st.ID, key, st.ID, dst); err != nil {
		s.warn("the apps' records did not come back with a document saved by replacement",
			slog.String("from", key), slog.String("to", dst), slog.String("err", err.Error()))
	}
}
