package dav

import (
	"context"
	"errors"
	"os"
	"path"
	"strings"

	"golang.org/x/net/webdav"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/space"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storageref"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// ⚠ filex's own directories (trash, version history, thumbnails, the desktop
// app's open-with working area) are judged by syspath.InDir, the one list
// every surface shares. This file used to carry its own three-name copy that
// did not know `.filex-open`, so a mounted drive was shown the desktop's
// working copies beside the person's own files (2026-09-21).

// davFS is the composite webdav.FileSystem: the first path segment picks a
// storage, the rest is storage-relative. One instance lives per request and
// carries the authenticated principal; ACL sets are cached per storage.
type davFS struct {
	h *Handler
	p *principal

	sets map[int64]*acl.Set
	// listed is the asked folder's content, read ahead (unreadable).
	listed *listing
	// describes is set for a PROPFIND (storageDir).
	describes bool

	// replaces is set for a MOVE and a COPY: the library calls RemoveAll for
	// what is at the destination, and then puts the new item there.
	replaces bool
	// turn is the destination's turn, held from before that RemoveAll to the
	// end of the request (endTurn).
	turn *heldTurn

	// places: a storage's id by the name a request calls it (place).
	places map[string]int64
}

type heldTurn struct {
	storageID int64
	rel       string
	done      func()
}

// takeTurn waits for rel's turn (writehook.Turn) and keeps it for the rest of
// the request. ⚠ Before the destination goes to the trash: taken after, a MOVE
// onto a file somebody else was writing trashed it and was then refused, and
// the name was left empty.
func (f *davFS) takeTurn(ctx context.Context, st *model.Storage, rel string) error {
	if f.inTurn(st, rel) {
		return nil
	}
	done, err := writehook.Turn(ctx, st.ID, rel)
	if err != nil {
		return err
	}
	f.endTurn()
	f.turn = &heldTurn{storageID: st.ID, rel: rel, done: done}
	return nil
}

func (f *davFS) inTurn(st *model.Storage, rel string) bool {
	return f.turn != nil && f.turn.storageID == st.ID && f.turn.rel == rel
}

func (f *davFS) endTurn() {
	if f.turn != nil {
		f.turn.done()
		f.turn = nil
	}
}

func newFS(h *Handler, p *principal) *davFS {
	return &davFS{h: h, p: p, sets: map[int64]*acl.Set{}, places: map[string]int64{}}
}

// split normalizes a webdav path into (storage-name, rel). Empty name means
// the /dav virtual root. ⚠ The pre-gate's own split (splitStoragePath): the
// two must never disagree about which storage and path a request is.
func (f *davFS) split(name string) (string, string) {
	return splitStoragePath(name)
}

// storageByName resolves an enabled storage the caller may see, plus its ACL
// set. Invisible/unknown storages yield os.ErrNotExist (no exists-oracle).
func (f *davFS) storageByName(ctx context.Context, name string) (*model.Storage, *acl.Set, error) {
	st, set, err := f.h.findStorage(ctx, f.p, name)
	if err != nil {
		return nil, nil, noteUnavailable(ctx, err)
	}
	if st == nil {
		return nil, nil, os.ErrNotExist
	}
	f.sets[st.ID] = set
	return st, set, nil
}

func (f *davFS) aclSet(ctx context.Context, st *model.Storage) (*acl.Set, error) {
	if set, ok := f.sets[st.ID]; ok {
		return set, nil
	}
	// Principal.ACL, never the resolver directly: it is the set bounded to
	// the credential's folder when the credential is confined to one.
	set, err := f.p.ACL(ctx, st)
	if err != nil {
		return nil, err
	}
	f.sets[st.ID] = set
	return set, nil
}

// canWrite is the FileSystem-level twin of Handler.gateWrite (defense in
// depth: even if a request slips past the pre-gate, mutations are refused
// here with os.ErrPermission).
//
// p is the per-user permission the mutation needs (internal/perm); the
// ≥editor level comes with it (acl.NeedLevel).
func (f *davFS) canWrite(ctx context.Context, st *model.Storage, set *acl.Set, rel string, p perm.Perm) error {
	if st.ReadOnly {
		return os.ErrPermission
	}
	if set.Effective(rel) < acl.LevelEditor || !set.Can(rel, p) {
		return os.ErrPermission
	}
	return nil
}

// writeNeed is what writing rel's bytes is: files.modify when something is
// there to replace, files.create when not.
func writeNeed(ctx context.Context, drv storage.Driver, rel string) perm.Perm {
	return protoperm.WriteNeed(ctx, drv, nil, rel)
}

// mapErr converts storage driver errors into fs-flavored ones the webdav
// library understands.
func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrNotFound):
		return os.ErrNotExist
	case errors.Is(err, storage.ErrReadOnly):
		return os.ErrPermission
	case errors.Is(err, storage.ErrUnsupported):
		return os.ErrPermission
	default:
		return err
	}
}

// ───────────────────────── webdav.FileSystem ──────────────────────────────

func (f *davFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	sname, rel := f.split(name)
	if sname == "" || syspath.InDir(rel) {
		return os.ErrPermission
	}
	if rel == "" {
		return os.ErrExist // the storage root always exists
	}
	st, set, err := f.storageByName(ctx, sname)
	if err != nil {
		return err
	}
	if err := f.canWrite(ctx, st, set, rel, perm.FilesCreate); err != nil {
		return err
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return err
	}
	mk, ok := drv.(storage.Mkdirer)
	if !ok {
		return storage.ErrUnsupported
	}
	// RFC 4918: MKCOL with a missing intermediate collection is 409 — the
	// webdav handler derives that from os.ErrNotExist.
	if parent := parentOf(rel); parent != "" {
		if obj, err := drv.Stat(ctx, parent); err != nil {
			return os.ErrNotExist
		} else if obj.Kind != storage.KindDirectory {
			return os.ErrNotExist
		}
	}
	if obj, err := drv.Stat(ctx, rel); err == nil && obj.Path != "" {
		return os.ErrExist
	}
	if err := mk.Mkdir(ctx, rel); err != nil {
		return noteMapErr(ctx, err)
	}
	f.h.syncMkdir(ctx, st, rel)
	return nil
}

func (f *davFS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	sname, rel := f.split(name)
	wantsWrite := flag&(os.O_WRONLY|os.O_RDWR) != 0

	// Virtual root: list the visible storages.
	if sname == "" {
		if wantsWrite {
			return nil, os.ErrPermission
		}
		return f.rootDir(ctx)
	}
	if syspath.InDir(rel) {
		return nil, os.ErrNotExist
	}
	st, set, err := f.storageByName(ctx, sname)
	if err != nil {
		return nil, err
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return nil, err
	}

	if wantsWrite {
		if rel == "" {
			return nil, os.ErrPermission
		}
		if err := f.canWrite(ctx, st, set, rel, writeNeed(ctx, drv, rel)); err != nil {
			return nil, err
		}
		if _, ok := drv.(storage.Writer); !ok {
			return nil, storage.ErrUnsupported
		}
		// ⚠⚠ A write-open with neither O_CREATE nor O_TRUNC is not an upload.
		// x/net/webdav makes exactly one: PROPPATCH opens its target os.O_RDWR
		// to ask whether it holds dead properties, then closes it. Handing that
		// open the upload spool made its Close commit an EMPTY spool over the
		// file — and Windows' WebDAV client PROPPATCHes the Win32 times after
		// every save, so every file saved through a mapped drive landed empty
		// (measured 2026-09-25, proppatch_keeps_body_test.go). It gets a handle
		// that describes the file and writes nothing.
		if flag&(os.O_CREATE|os.O_TRUNC) == 0 {
			obj, err := drv.Stat(ctx, rel)
			if err != nil {
				return nil, mapErr(err)
			}
			return &propFile{info: newFileInfo(obj)}, nil
		}
		// PUT is O_RDWR|O_CREATE|O_TRUNC, the LOCK-create path is
		// O_RDWR|O_CREATE — either way the upload spools to a temp file and
		// lands on the driver at Close (drivers write whole objects).
		if flag&os.O_CREATE == 0 {
			if _, err := drv.Stat(ctx, rel); err != nil {
				return nil, mapErr(err)
			}
		}
		if parent := parentOf(rel); parent != "" {
			if obj, err := drv.Stat(ctx, parent); err != nil || obj.Kind != storage.KindDirectory {
				return nil, os.ErrNotExist // → 409 Conflict on PUT
			}
		}
		return newWriteFile(ctx, f.h, f.p, st, drv, rel, f.inTurn(st, rel))
	}

	// Read side.
	if rel == "" {
		return f.storageDir(ctx, st, set, drv, rel)
	}
	if !set.CanSee(rel) {
		return nil, os.ErrNotExist
	}
	// Where the bytes are: the driver, or filex's staging area while a staged
	// upload is still transferring. A GET must work during that window, and the
	// PROPFIND/GET size and ETag must be the committed ones — the driver has
	// nothing to describe yet.
	src, err := f.h.cfg.Body.Resolve(ctx, drv, st.ID, rel, nil)
	if err != nil {
		return nil, err
	}
	obj, err := src.Stat(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	if obj.Kind == storage.KindDirectory {
		return f.storageDir(ctx, st, set, drv, rel)
	}
	return newReadFile(ctx, src, newFileInfo(obj)).tracked(st.ID, rel), nil
}

func (f *davFS) RemoveAll(ctx context.Context, name string) error {
	sname, rel := f.split(name)
	if sname == "" || rel == "" || syspath.InDir(rel) {
		return os.ErrPermission // never delete the root or a whole storage
	}
	st, set, err := f.storageByName(ctx, sname)
	if err != nil {
		return err
	}
	if !set.CanSee(rel) {
		return os.ErrNotExist
	}
	if err := f.canWrite(ctx, st, set, rel, perm.FilesDelete); err != nil {
		return err
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return err
	}
	if f.replaces {
		if err := f.takeTurn(ctx, st, rel); err != nil {
			return noteMapErr(ctx, err)
		}
	}
	obj, err := drv.Stat(ctx, rel)
	if err != nil {
		return mapErr(err)
	}
	// From the moment the storage's row gate is held the change detaches
	// from the client: one that gives up on a folder's DELETE must not leave
	// it half in the trash (storage.DetachMutation). The gate is waited for
	// on the request (a client gone by then deletes nothing), and the item is
	// asked again under it: a DELETE that waited does not trash a file that
	// took the old one's place meanwhile (protocolsync.StillAsSeen, sec055).
	unchanged := protocolsync.StillAsSeen(drv, rel, obj)

	// DAV DELETE is a SOFT delete, mirroring the manager UI: the bytes are
	// renamed into `.filex-trash/<key>` so they stay restorable via the trash
	// service. trash.Put is the shared implementation every surface uses — it
	// covers the single-rename case, the per-object walk an object store needs
	// for a folder, and the Copy+Delete fallback for drivers without Move.
	//
	// The bytes and the DB bookkeeping below both run detached (above): once
	// the bytes have moved, a client that hangs up mid-DELETE must not leave
	// the node row pointing at a path the file no longer occupies.

	// The row it has now says which entry of the trash it becomes.
	var doc *model.Node
	if obj.Kind != storage.KindDirectory && obj.Size > 0 {
		doc = f.h.nodeAt(ctx, st, rel)
	}
	// The bytes and the rows go under the storage's row gate (Syncer.Discard,
	// internal/rowgate): a storage scan never judges the catalogue between
	// the two (issue #201).
	out, terr := f.h.sync.Discard(ctx, st, drv, rel, unchanged)
	switch {
	case terr == nil && out.Trashed:
		if doc != nil {
			f.h.noteTrashed(f.p, st, rel, doc.ID)
		}
		return nil

	case terr == nil && out.Missing:
		// Source already gone (stale index / out-of-band delete): Discard
		// dropped the cache rows outright rather than trashing a phantom.
		return nil

	case errors.Is(terr, trash.ErrUnsupported):
		// A delete for good is files.purge as well as files.delete.
		if !set.Can(rel, perm.FilesPurge) {
			return os.ErrPermission
		}
		// The driver can neither Move nor Copy, so there is no way to keep the
		// bytes. Delete them for real — and drop the rows instead of soft
		// deleting, so nothing shows up in the trash offering a Restore that
		// could never work.
		del, ok := drv.(storage.Deleter)
		if !ok {
			return storage.ErrUnsupported
		}
		if obj.Kind == storage.KindDirectory {
			// Object stores have no real object at a prefix, so a single
			// Delete of it is driver-dependent: files first, then a
			// best-effort sweep of the marker variants. The bytes and the
			// rows a batch at a time under the storage's row gate
			// (Syncer.PurgeTree): a folder of many objects does not hold the
			// storage's scan off for all of its deletes.
			return mapErr(f.h.sync.PurgeTree(ctx, st, del, rel, func(ctx context.Context) ([]string, error) {
				return walkFiles(ctx, drv, rel)
			}, unchanged))
		}
		// The bytes, then the rows, under the storage's row gate
		// (Syncer.Purge).
		return mapErr(f.h.sync.Purge(ctx, st, rel, func(ctx context.Context) error {
			if err := del.Delete(ctx, rel); err != nil && !storage.Gone(err) {
				return err
			}
			return nil
		}, unchanged))

	default:
		return mapErr(terr)
	}
}

func (f *davFS) Rename(ctx context.Context, oldName, newName string) error {
	sSrc, relSrc := f.split(oldName)
	sDst, relDst := f.split(newName)
	if sSrc == "" || relSrc == "" || sDst == "" || relDst == "" {
		return os.ErrPermission
	}
	if syspath.InDir(relSrc) || syspath.InDir(relDst) {
		return os.ErrPermission
	}
	if sSrc != sDst {
		return os.ErrPermission // cross-storage MOVE unsupported (pre-gated too)
	}
	st, set, err := f.storageByName(ctx, sSrc)
	if err != nil {
		return err
	}
	if !set.CanSee(relSrc) {
		return os.ErrNotExist
	}
	// ⚠ An overwriting MOVE reaches here only after x/net/webdav has removed
	// the destination through RemoveAll — so replacing a file by moving onto
	// it needs files.delete there, where SFTP's posix-rename asks
	// files.modify. Stricter, never looser.
	// A new name in the same folder is files.rename, another folder
	// files.move, both at once needs both.
	for _, p := range perm.RelocateNeeds(st.ID, relSrc, st.ID, relDst) {
		if err := f.canWrite(ctx, st, set, relSrc, p); err != nil {
			return err
		}
		if err := f.canWrite(ctx, st, set, relDst, p); err != nil {
			return err
		}
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return err
	}
	mv, ok := drv.(storage.Mover)
	if !ok {
		return storage.ErrUnsupported
	}
	obj, err := drv.Stat(ctx, relSrc)
	if err != nil {
		return mapErr(err)
	}
	// The bytes, then the rows, under the storage's row gate
	// (Syncer.Relocate, internal/rowgate): a storage scan never sees the
	// folder at its new name while its rows still sit at the old one (issues
	// #192 and #201). The gate is waited for on the request; once it is held,
	// a folder MOVE the client gives up on is finished all the same
	// (storage.DetachMutation). x/net/webdav checked the destination before
	// it got here (free, or removed for Overwrite: T): asked again under the
	// gate, with the source, a MOVE that waited refuses a file that landed on
	// the name meanwhile instead of replacing it (sec055).
	relocate := f.h.sync.Relocate
	if f.inTurn(st, relDst) {
		relocate = f.h.sync.RelocateInTurn
	}
	err = relocate(ctx, st, relSrc, relDst, func(ctx context.Context) error {
		err := mv.Move(ctx, relSrc, relDst)
		if err == nil {
			return nil
		}
		if obj.Kind != storage.KindDirectory || errors.Is(err, storage.ErrMoveAcross) {
			return err
		}
		// Directory Move failed (typical for object stores) — move each
		// file under the prefix instead.
		files, werr := walkFiles(ctx, drv, relSrc)
		if werr != nil {
			return err
		}
		prefix := strings.TrimRight(relSrc, "/") + "/"
		for _, fp := range files {
			if merr := mv.Move(ctx, fp, relDst+"/"+strings.TrimPrefix(fp, prefix)); merr != nil {
				return merr
			}
		}
		if del, ok := drv.(storage.Deleter); ok {
			_ = del.Delete(ctx, relSrc)
			_ = del.Delete(ctx, prefix)
		}
		return nil
	}, protocolsync.StillAsSeen(drv, relSrc, obj), f.h.sync.StillFree(st, drv, relDst, relSrc))
	if err == nil && obj.Kind != storage.KindDirectory {
		f.h.noteMoved(context.WithoutCancel(ctx), f.p, st, drv, relSrc, relDst)
	}
	return noteMapErr(ctx, err)
}

func (f *davFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	sname, rel := f.split(name)
	if sname == "" {
		return syntheticDirInfo("/"), nil
	}
	if syspath.InDir(rel) {
		return nil, os.ErrNotExist
	}
	st, set, err := f.storageByName(ctx, sname)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		// Storage root — synthesized: not every driver can Stat "".
		return syntheticDirInfo(st.Name), nil
	}
	if !set.CanSee(rel) {
		return nil, os.ErrNotExist
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return nil, err
	}
	// Same source resolution as OpenFile: a staged file must report the size
	// and ETag it was committed with, not the backend's absence.
	src, err := f.h.cfg.Body.Resolve(ctx, drv, st.ID, rel, nil)
	if err != nil {
		return nil, err
	}
	obj, err := src.Stat(ctx)
	if err != nil {
		return nil, noteMapErr(ctx, err)
	}
	return newFileInfo(obj), nil
}

// place is where the lock table keeps a name: by the storage's id, so that a
// storage reached by its name and by its uid is one storage, and two tenants'
// storages of one name are two (davlock.Handler.Place). A name that leads to
// no storage of the caller's is nowhere: nothing can be locked there.
func (f *davFS) place(ctx context.Context, name string) (filelock.Place, error) {
	sname, rel := f.split(name)
	if at, ok := f.places[sname]; ok {
		return filelock.At(at, rel), nil
	}
	id, err := int64(-1), error(nil)
	if sname != "" {
		var st *model.Storage
		if st, _, err = f.h.findStorage(ctx, f.p, sname); err != nil {
			return filelock.Place{}, noteUnavailable(ctx, err)
		}
		if st != nil {
			id = st.ID
		}
	}
	f.places[sname] = id
	if id < 0 {
		return filelock.At(id, name), nil
	}
	return filelock.At(id, rel), nil
}

// exists says whether something is at name, for the lock table alone
// (davlock.Handler.Exists): a lock ends when what it is on is gone, which is
// not the caller's to see or not. Unlike Stat it therefore asks no grant,
// answers "gone" only to the storage's own "not found", and leaves no note on
// the request for a status of its own (refusal.go).
func (f *davFS) exists(ctx context.Context, name string) (bool, error) {
	sname, rel := f.split(name)
	st, err := storageref.Resolve(ctx, f.h.cfg.Store, sname)
	if err != nil {
		return false, err
	}
	if st == nil || rel == "" {
		return st != nil, nil
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return false, err
	}
	src, err := f.h.cfg.Body.Resolve(ctx, drv, st.ID, rel, nil)
	if err != nil {
		return false, err
	}
	if _, err = src.Stat(ctx); errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// ─────────────────────────── directory listings ───────────────────────────

// rootDir lists the storages visible to the caller as collections.
func (f *davFS) rootDir(ctx context.Context) (webdav.File, error) {
	// One that cannot be asked about fails the list: left out, it would look
	// removed.
	visible, err := f.p.VisibleStorages(ctx, f.h.cfg.Store, func(st *model.Storage) (*acl.Set, error) { return f.aclSet(ctx, st) })
	if err != nil {
		return nil, noteUnavailable(ctx, err)
	}
	infos := make([]os.FileInfo, 0, len(visible))
	for _, st := range visible {
		infos = append(infos, syntheticDirInfo(st.Name))
	}
	// A drive mapped to /dav itself asks the root: the storages added up.
	return withQuota(ctx, newDirFile(syntheticDirInfo("/"), infos), func() space.Figures {
		return f.h.cfg.Space.Root(ctx, visible)
	}), nil
}

// listing is one folder's content, read before the library walked to it.
type listing struct {
	storage int64
	rel     string
	objs    []storage.Object
}

// list is drv.List, or what unreadable has just read of the same folder.
func (f *davFS) list(ctx context.Context, st *model.Storage, drv storage.Driver, rel string) ([]storage.Object, error) {
	if l := f.listed; l != nil && l.storage == st.ID && l.rel == rel {
		f.listed = nil
		return l.objs, nil
	}
	return drv.List(ctx, rel)
}

// unreadable reports whether urlPath, the folder a PROPFIND asks the content
// of, is one the server's own account may not list. The library skips such a
// folder's content without a word, wherever it meets one, and it has sent the
// 207 and the folder's own entry by then: the folder asked for read as an
// empty one, and a one-way sync client deleted its copy of everything in it.
// So that folder is asked here first, and what it answers is what the walk
// lists (list). Every other failure is the walk's to answer.
func (f *davFS) unreadable(ctx context.Context, urlPath string) bool {
	sname, rel, ok := splitDavPath(urlPath)
	if !ok || sname == "" || syspath.InDir(rel) {
		return false
	}
	st, set, err := f.storageByName(ctx, sname)
	if err != nil || (rel != "" && !set.CanSee(rel)) {
		return false
	}
	drv, err := f.h.cfg.Resolver(st.ID)
	if err != nil {
		return false
	}
	objs, err := drv.List(ctx, rel)
	if err == nil {
		f.listed = &listing{storage: st.ID, rel: rel, objs: objs}
	}
	return errors.Is(mapErr(err), os.ErrPermission)
}

// storageDir lists one directory of a storage, filtered by ACL visibility
// and the internal-bucket blocklist.
func (f *davFS) storageDir(ctx context.Context, st *model.Storage, set *acl.Set, drv storage.Driver, rel string) (webdav.File, error) {
	if rel != "" && !set.CanSee(rel) {
		return nil, os.ErrNotExist
	}
	objs, err := f.list(ctx, st, drv, rel)
	// ⚠ The library opens a folder to describe it too, and leaves out one that
	// does not open: a folder the server's own account may not list was missing
	// from its parent's listing, which a sync client reads as deleted, and
	// asked for itself (Depth 0) it was a 200 with nothing in it. It is there;
	// only its content cannot be read. For a PROPFIND alone: a COPY has made
	// the new folder by the time it reads the old one.
	var unlisted error
	if err = mapErr(err); f.describes && errors.Is(err, os.ErrPermission) {
		unlisted = err
	} else if err != nil {
		return nil, err
	}
	infos := make([]os.FileInfo, 0, len(objs))
	for _, o := range objs {
		if syspath.IsDirName(o.Name) {
			continue
		}
		childRel := acl.CleanRel(o.Path)
		if childRel == "" {
			childRel = acl.CleanRel(path.Join(rel, o.Name))
		}
		if !set.CanSee(childRel) {
			continue
		}
		infos = append(infos, newFileInfo(o))
	}
	fiName := st.Name
	if rel != "" {
		fiName = path.Base(rel)
	}
	dir := newDirFile(syntheticDirInfo(fiName), infos)
	dir.unlisted = unlisted
	return withQuota(ctx, dir, func() space.Figures {
		return f.h.cfg.Space.Storage(ctx, st, rel)
	}), nil
}

// ────────────────────────────── helpers ───────────────────────────────────

// parentOf returns the parent of a clean rel path ("" at storage root).
func parentOf(rel string) string {
	dir := path.Dir(rel)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

// walkFiles collects every FILE path under dir (recursive), bounded to keep
// a runaway listing from pinning the process.
func walkFiles(ctx context.Context, drv storage.Driver, dir string) ([]string, error) {
	const maxEntries = 50000
	var out []string
	var walk func(string, int) error
	walk = func(d string, depth int) error {
		if depth > 64 {
			return errors.New("dav: directory tree too deep")
		}
		objs, err := drv.List(ctx, d)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				return nil
			}
			return err
		}
		for _, o := range objs {
			p := o.Path
			if acl.CleanRel(p) == "" {
				p = path.Join(d, o.Name)
			}
			if o.Kind == storage.KindDirectory {
				if err := walk(p, depth+1); err != nil {
					return err
				}
				continue
			}
			out = append(out, acl.CleanRel(p))
			if len(out) > maxEntries {
				return errors.New("dav: too many entries")
			}
		}
		return nil
	}
	if err := walk(dir, 0); err != nil {
		return nil, err
	}
	return out, nil
}
