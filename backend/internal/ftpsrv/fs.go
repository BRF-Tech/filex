package ftpsrv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	iofs "io/fs"
	"log/slog"
	"math"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	ftpserver "github.com/fclairamb/ftpserverlib"
	"github.com/spf13/afero"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/space"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// One session's view of the tree, in the shape ftpserverlib asks for.
//
// The path model is the one every other protocol uses: the first segment names
// a STORAGE, the rest is storage-relative. Four protocols disagreeing about
// what a storage is called is how somebody ends up unable to find, over one,
// the folder they made over another.
//
// ⚠ The library's ClientDriver is an `afero.Fs`, which is a filesystem
// interface with more verbs than FTP has. Only the ones an FTP client can
// actually reach are implemented; the rest return ErrUnsupported rather than a
// plausible-looking approximation of a filesystem filex does not have.

// ⚠ filex's own directories (trash, version history, thumbnails, the desktop
// app's open-with working area) are judged by syspath.InDir, the one list
// every surface shares. This file used to carry its own three-name copy that
// did not know `.filex-open`, so an FTPS client was shown the desktop's
// working copies beside the person's own files (2026-09-21).

type fs struct {
	srv       *Server
	principal *protocolauth.Principal
	ctx       context.Context

	mu   sync.Mutex
	sets map[int64]*acl.Set
}

func newFS(srv *Server, p *protocolauth.Principal) *fs {
	return &fs{srv: srv, principal: p, ctx: p.WithContext(context.Background()), sets: map[int64]*acl.Set{}}
}

// from puts the file activity log's source on the session: the client's
// address, the protocol and the API key it signed in with (a password names
// none).
func (f *fs) from(remote string) *fs {
	cred := ""
	if f.principal != nil && f.principal.Token != nil {
		cred = "token:" + f.principal.Token.Label
	}
	f.ctx = activity.WithSource(f.ctx, activity.Source{IP: remote, Protocol: activity.ProtocolFTPS, Credential: cred})
	return f
}

func (f *fs) Name() string { return "filex" }

// ─────────────────────────── resolution ───────────────────────────

type target struct {
	Storage *model.Storage
	Set     *acl.Set
	Rel     string
}

func (t target) isRoot() bool { return t.Storage == nil }

func splitPath(p string) (string, string) {
	rest := strings.Trim(path.Clean("/"+p), "/")
	if rest == "" || rest == "." {
		return "", ""
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i], acl.CleanRel(rest[i+1:])
	}
	return rest, ""
}

// resolve applies the tenant boundary, the grants and the confinement.
//
// ⚠ os.ErrNotExist for anything the caller may not see — never a permission
// error. FTP reports 550 for both, but the MESSAGE differs and "permission
// denied" on a path that does not exist confirms that it does. Same rule as
// every other protocol here.
func (f *fs) resolve(p string) (target, error) {
	name, rel := splitPath(p)
	if name == "" {
		return target{}, nil
	}
	if syspath.InDir(rel) {
		return target{}, os.ErrNotExist
	}
	// Tenant, grants and the credential's confinement in one question
	// (protocolauth.FindStorage). Inside a confined credential's own storage
	// the grant set is bounded to the folder (Principal.ACL): the folder and
	// what is in it answer as the grants say, the folders on the way to it are
	// listed with nothing but the next step in them (canTraverse), and nothing
	// else is there.
	st, set, err := f.principal.FindStorage(f.ctx, f.srv.cfg.Store, name, f.aclSet)
	if err != nil {
		// Not "not there": a sync client reads that as deleted.
		return target{}, serverFault(err)
	}
	if st == nil {
		return target{}, os.ErrNotExist
	}
	return target{Storage: st, Set: set, Rel: rel}, nil
}

func (f *fs) aclSet(st *model.Storage) (*acl.Set, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sets[st.ID]; ok {
		return s, nil
	}
	s, err := f.principal.ACL(f.ctx, st)
	if err != nil {
		return nil, err
	}
	f.sets[st.ID] = s
	return s, nil
}

// The gates below ask two things: what the ACCOUNT may do here (the grant
// set) and what the CREDENTIAL may do (Principal.HasScope — an API token used
// as the password carries its verbs into the session: `read` to list and
// download, `write` to create, change and move, `delete` to remove; a password
// carries every verb, as before).

// canTraverse is the LISTING and STAT door, and it is deliberately not
// canRead.
//
// ⚠⚠ A grant is per-FOLDER, so a caller can hold viewer on `main/projects/acme`
// and nothing at all on `main` or `main/projects`. Asking for viewer on the
// ancestor refuses the two levels ABOVE the grant — which means the folder the
// caller was actually given cannot be reached, because there is no way to `cd`
// into it. acl.Set.CanSee exists for exactly this: it answers true for an
// ancestor of a granted path so it renders as a traversal node, and the
// per-entry filter in the listing keeps the caller's siblings out of view.
// (Measured 2026-08-16: `ls /main` over SFTP, FTPS and NFS answered "no such
// file" for a user holding a subfolder grant. The web explorer showed the same
// tree correctly, because it has always used CanSee.)
//
// Reading a file's BYTES still requires viewer on the file itself — see
// canRead — so traversal never becomes access.
func (f *fs) canTraverse(t target) bool {
	return f.principal.HasScope(auth.VerbRead) && t.Set != nil && t.Set.CanSee(t.Rel)
}

// canRead is the door for a file's CONTENT: viewer on the path itself, never
// inherited from being on the way to a grant. canTraverse above is what lets a
// caller walk to their folder; this is what lets them open what is in it.
//
// Reading a file's bytes over this protocol IS a download, so it also needs
// files.download (internal/perm): there is no preview here to leave open.
func (f *fs) canRead(t target) bool {
	return f.principal.HasScope(auth.VerbRead) && protoperm.CanRead(t.Set, t.Rel)
}

// canDo is the door for every change: the storage is writable, no app lock
// refuses the path, and the caller may take action p there — the level it
// needs (≥editor for every mutation) AND the per-user permission.
func (f *fs) canDo(t target, p perm.Perm) bool {
	return f.principal.HasScope(protoperm.VerbFor(p)) && protoperm.CanDo(f.ctx, t.Set, t.Storage, f.srv.cfg.ACL, t.Rel, p)
}

// writeNeed is what writing t's bytes is: files.modify when something is
// there to replace, files.create when not.
func (f *fs) writeNeed(t target) perm.Perm {
	drv, err := f.driverFor(t)
	return protoperm.WriteNeed(f.ctx, drv, err, t.Rel)
}

func (f *fs) driverFor(t target) (storage.Driver, error) {
	if t.Storage == nil {
		return nil, os.ErrInvalid
	}
	return f.srv.cfg.Resolver(t.Storage.ID)
}

func (f *fs) visibleStorages() ([]*model.Storage, error) {
	sts, err := f.principal.VisibleStorages(f.ctx, f.srv.cfg.Store, f.aclSet)
	if err != nil {
		return nil, serverFault(err)
	}
	return sts, nil
}

// ─────────────────────────── listing ───────────────────────────

// ReadDir implements ClientDriverExtensionFileList — the listing verb.
func (f *fs) ReadDir(name string) ([]os.FileInfo, error) {
	t, err := f.resolve(name)
	if err != nil {
		return nil, err
	}
	if t.isRoot() {
		sts, err := f.visibleStorages()
		if err != nil {
			return nil, err
		}
		out := make([]os.FileInfo, 0, len(sts))
		for _, st := range sts {
			set, _ := f.aclSet(st)
			out = append(out, storageInfo(st, set))
		}
		return out, nil
	}
	if !f.canTraverse(t) {
		return nil, os.ErrNotExist
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return nil, err
	}
	objs, err := drv.List(f.ctx, t.Rel)
	if err != nil {
		return nil, mapStorageErr(err)
	}
	out := make([]os.FileInfo, 0, len(objs))
	for _, o := range objs {
		rel := path.Join(t.Rel, o.Name)
		if syspath.InDir(rel) {
			continue
		}
		// ⚠ FILTER, never reject: a listing that fails because one entry is out
		// of reach hides the whole directory from somebody who can see the rest.
		if !t.Set.CanSee(rel) {
			continue
		}
		if !listable(o.Name) {
			continue
		}
		out = append(out, objectInfo(o, t.Set.Effective(rel)))
	}
	return out, nil
}

// listable reports whether a name can stand in an FTP listing.
//
// ⚠ FTP is line-based: LIST, NLST and MLSD write one entry per CRLF-ended
// line on the data connection, and STAT of a folder writes them on the
// CONTROL connection, where every line is a reply. A name holding a CR or a
// LF - legal on a Linux disk; no filex door gives one any more
// (internal/leafname), but a file made on the storage itself or earlier
// still has it - would end its entry early and start another line: a stray entry
// in the listing, or a line the client reads as the server's reply. Such a
// name cannot be addressed over FTP anyway (no command can carry it), so it
// is left out of the listing, like an entry the caller may not see; the
// other surfaces still show it (task #238).
func listable(name string) bool {
	return !strings.ContainsAny(name, "\r\n")
}

// Stat answers the size/type questions a client asks before a transfer.
func (f *fs) Stat(name string) (os.FileInfo, error) {
	t, err := f.resolve(name)
	if err != nil {
		return nil, err
	}
	if t.isRoot() {
		return rootInfo(), nil
	}
	if !f.canTraverse(t) {
		return nil, os.ErrNotExist
	}
	if t.Rel == "" {
		return storageInfo(t.Storage, t.Set), nil
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return nil, err
	}
	// The shared read door: an object whose bytes are still in the staging area
	// of an upload has to stat as the file it will be, or a client sees a file
	// it cannot download.
	src, err := f.srv.cfg.Body.Resolve(f.ctx, drv, t.Storage.ID, t.Rel, nil)
	if err != nil {
		return nil, mapStorageErr(err)
	}
	obj, err := src.Stat(f.ctx)
	if err != nil {
		return nil, mapStorageErr(err)
	}
	obj.Name = path.Base(t.Rel)
	return objectInfo(obj, t.Set.Effective(t.Rel)), nil
}

// ─────────────────────────── mutation ───────────────────────────

func (f *fs) Mkdir(name string, _ os.FileMode) error {
	t, err := f.resolve(name)
	if err != nil {
		return err
	}
	if t.isRoot() || t.Rel == "" {
		// Creating a storage needs a driver, a path and credentials; MKD
		// cannot express any of that.
		return os.ErrPermission
	}
	if !f.canDo(t, perm.FilesCreate) {
		return os.ErrPermission
	}
	if err := refuseName(t.Rel); err != nil {
		return err
	}
	if err := f.encryptedOnly(f.srv.door().Name(f.ctx, t.Storage.ID, t.Rel)); err != nil {
		return err
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return err
	}
	mk, ok := drv.(storage.Mkdirer)
	if !ok {
		return storage.ErrUnsupported
	}
	if err := mk.Mkdir(f.ctx, t.Rel); err != nil {
		return mapStorageErr(err)
	}
	f.srv.syncer.FolderMade(f.ctx, t.Storage, t.Rel)
	return nil
}

// MkdirAll is afero's recursive form. FTP has no such command, but the library
// asks for the interface; making it the same thing keeps the two honest.
func (f *fs) MkdirAll(name string, perm os.FileMode) error { return f.Mkdir(name, perm) }

// Remove is DELE: it deletes a FILE — to the TRASH, like every other surface.
// DELE on a folder, empty or not, answers 550 "is a directory" and removes
// nothing: a folder goes only by RMD (protocolsync.CheckRemoveFile).
func (f *fs) Remove(name string) error { return f.discard(name, false) }

// discard sends name to the trash: a file (folder false), or a folder RMD
// found empty (folder true).
func (f *fs) discard(name string, folder bool) error {
	t, err := f.resolve(name)
	if err != nil {
		return err
	}
	if t.isRoot() || t.Rel == "" {
		return os.ErrPermission
	}
	if !f.canDo(t, perm.FilesDelete) {
		return os.ErrPermission
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return err
	}
	if !folder {
		if err := protocolsync.CheckRemoveFile(f.ctx, drv, t.Rel); err != nil {
			return mapStorageErr(err)
		}
	}
	// The bytes and the rows under the storage's row gate (Syncer.Discard,
	// Purge; issue #201): a storage scan never judges the catalogue between
	// the two.
	out, terr := f.srv.syncer.Discard(f.ctx, t.Storage, drv, t.Rel)
	switch {
	case terr == nil && out.Trashed:
		return nil
	case terr == nil && out.Missing:
		return os.ErrNotExist
	case errors.Is(terr, trash.ErrUnsupported):
		// No trash on this storage: the delete is for good — files.purge.
		if !f.canDo(t, perm.FilesPurge) {
			return os.ErrPermission
		}
		del, ok := drv.(storage.Deleter)
		if !ok {
			return storage.ErrUnsupported
		}
		return mapStorageErr(f.srv.syncer.Purge(f.ctx, t.Storage, t.Rel, func(ctx context.Context) error {
			if derr := del.Delete(ctx, t.Rel); derr != nil && !storage.Gone(derr) {
				return derr
			}
			return nil
		}))
	default:
		return mapStorageErr(terr)
	}
}

// RemoveDir implements ClientDriverExtensionRemoveDir, so RMD and DELE are
// told apart: RMD removes an EMPTY folder (to the trash, like DELE). A folder
// with something in it answers 550 "directory not empty", RMD on a file 550
// "not a directory", and nothing goes to the trash
// (protocolsync.CheckRmdir, task #238).
func (f *fs) RemoveDir(name string) error {
	t, err := f.resolve(name)
	if err != nil {
		return err
	}
	if t.isRoot() || t.Rel == "" {
		return os.ErrPermission
	}
	if !f.canDo(t, perm.FilesDelete) {
		return os.ErrPermission
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return err
	}
	if err := protocolsync.CheckRmdir(f.ctx, drv, t.Rel); err != nil {
		return mapStorageErr(err)
	}
	return f.discard(name, true)
}

// RemoveAll is afero's recursive form, which ftpserverlib calls for SITE
// RMDIR. It is RMD here: a folder goes only when it is empty (the owner's
// decision for 0.57; nothing removes a tree over FTP).
func (f *fs) RemoveAll(name string) error { return f.RemoveDir(name) }

func (f *fs) Rename(oldname, newname string) error {
	src, err := f.resolve(oldname)
	if err != nil {
		return err
	}
	dst, err := f.resolve(newname)
	if err != nil {
		return err
	}
	if src.isRoot() || dst.isRoot() || src.Rel == "" || dst.Rel == "" {
		return os.ErrPermission
	}
	// ⚠ Both ends: a rename is a delete of one path and a create of another,
	// so checking only the destination would let a caller move a file OUT of a
	// subtree they may not write.
	// A new name in the same folder is files.rename, another folder
	// files.move, both at once needs both (internal/perm); replacing what is
	// at the destination is also files.modify there.
	for _, p := range perm.RelocateNeeds(src.Storage.ID, src.Rel, dst.Storage.ID, dst.Rel) {
		if !f.canDo(src, p) || !f.canDo(dst, p) {
			return os.ErrPermission
		}
	}
	if f.writeNeed(dst) == perm.FilesModify && !f.canDo(dst, perm.FilesModify) {
		return os.ErrPermission
	}
	// A NEW name is asked of the one rule (internal/leafname); moving an item
	// into another folder under the name it already has gives it nothing new.
	if path.Base(dst.Rel) != path.Base(src.Rel) {
		if err := refuseName(dst.Rel); err != nil {
			return err
		}
	}
	if src.Storage.ID != dst.Storage.ID {
		// Across storages this is a copy plus a delete — an async operation in
		// filex. Refusing is honest; answering before any bytes moved is not.
		return storage.ErrUnsupported
	}
	drv, err := f.driverFor(src)
	if err != nil {
		return err
	}
	mover, ok := drv.(storage.Mover)
	if !ok {
		return storage.ErrUnsupported
	}
	// An RNTO puts the source's bytes at the new path: not where they would
	// become downloadable while they are not where they are
	// (protoperm.TreeDownloadLifted - a folder by every file below it).
	_, lifted, lerr := protoperm.TreeDownloadLifted(f.ctx, drv, src.Set, src.Rel, dst.Set, dst.Rel)
	if lerr != nil {
		return mapStorageErr(lerr)
	}
	if lifted {
		return os.ErrPermission
	}
	// Nor what is inside a folder where this account may not write it, or from
	// where it may not take it
	// (protoperm.TreeLandingRefused); the two paths were asked above.
	kept, lerr := protoperm.TreeLandingRefused(f.ctx, drv, src.Set, src.Rel, dst.Set, dst.Rel, false,
		perm.RelocateNeeds(src.Storage.ID, src.Rel, dst.Storage.ID, dst.Rel)...)
	if lerr != nil {
		return mapStorageErr(lerr)
	}
	if kept.Refused() {
		return os.ErrPermission
	}
	// Nothing readable is renamed into an encrypted folder: refused here, both
	// names are as they were.
	if err := f.encryptedOnly(f.srv.door().Carried(f.ctx, src.Storage.ID, src.Rel, dst.Storage.ID, dst.Rel)); err != nil {
		return err
	}
	// Who may encrypt (internal/e2epolicy): an RNTO onto a key file's or a
	// `.fxe`'s name is asked as a STOR of the file there would be (onto a
	// file it replaces it, onto nothing or a folder it creates one), unless
	// it is free: a folder, a `.fxe` that stays a `.fxe`, a key file that
	// stays its own folder's (protoperm.RenameEncryptionAllowed). A rule that
	// could not be decided says so in the reply rather than "permission
	// denied"; ftpserverlib answers any failed RNTO 550.
	switch protoperm.RenameEncryptionAllowed(f.ctx, f.srv.cfg.E2EPolicy, drv, src.Storage, src.Rel, dst.Rel) {
	case protoperm.EncryptionRefused:
		return os.ErrPermission
	case protoperm.EncryptionUndecided:
		return protoperm.ErrEncryptionUndecided
	}
	// The bytes, then the rows, under the storage's row gate
	// (Syncer.Relocate, issue #201), waited for on the session; once held,
	// the rename runs to its end (sec055).
	return mapStorageErr(f.srv.syncer.Relocate(f.ctx, src.Storage, src.Rel, dst.Rel, func(ctx context.Context) error {
		return mover.Move(ctx, src.Rel, dst.Rel)
	}))
}

// Chtimes carries the MFMT command — the one attribute filex can keep, and the
// one a sync tool needs kept or it copies everything again next run.
func (f *fs) Chtimes(name string, _ time.Time, mtime time.Time) error {
	t, err := f.resolve(name)
	if err != nil {
		return err
	}
	// Clients set times right after every upload: either half of writing is
	// enough to touch a timestamp.
	if t.isRoot() || (!f.canDo(t, perm.FilesModify) && !f.canDo(t, perm.FilesCreate)) {
		return os.ErrPermission
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return err
	}
	toucher, ok := drv.(storage.Toucher)
	if !ok {
		return storage.ErrUnsupported
	}
	if err := f.srv.syncer.SetMtime(f.ctx, t.Storage, drv, toucher, t.Rel, mtime); err != nil {
		return mapStorageErr(err)
	}
	return nil
}

// Chmod and Chown have no meaning here.
//
// ⚠ They return nil rather than an error: clients (and `lftp` in particular)
// chmod after an upload out of habit, and a failure there turns a completed
// transfer into a reported error. The permission bits filex reports are
// synthesised from the ACL and were never the client's to set — see fileinfo.go.
func (f *fs) Chmod(string, os.FileMode) error { return nil }
func (f *fs) Chown(string, int, int) error    { return nil }

// ─────────────────────────── transfers ───────────────────────────

// GetHandle implements ClientDriverExtentionFileTransfer: one door for both
// directions, which is where the read and write paths live (see transfer.go).
func (f *fs) GetHandle(name string, flags int, offset int64) (ftpserver.FileTransfer, error) {
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		return f.openWrite(name, flags, offset)
	}
	return f.openRead(name, offset)
}

// GetAvailableSpace answers AVBL, so a client can see before a transfer what it
// would otherwise learn at the end of one.
//
// The figure is internal/space's, the one every surface gives: the storage's
// own disk (the storages added up, at the root), capped by the account's
// quota. Only a location nothing could measure gets the stand-in: zero would
// make clients report a full disk and refuse to start.
func (f *fs) GetAvailableSpace(dirName string) (int64, error) {
	t, err := f.resolve(dirName)
	if err != nil {
		return 0, err
	}
	var fig space.Figures
	if t.isRoot() {
		sts, err := f.visibleStorages()
		if err != nil {
			return 0, err
		}
		fig = f.srv.cfg.Space.Root(f.ctx, sts)
	} else {
		fig = f.srv.cfg.Space.Storage(f.ctx, t.Storage, t.Rel)
	}
	return int64(min(fig.OrStandIn().Free, math.MaxInt64)), nil
}

// ─────────────────────────── afero leftovers ───────────────────────────

// The library takes an afero.Fs, but with the FileTransfer and FileList
// extensions implemented above it never calls these. They refuse rather than
// approximate: a half-built afero.File would be a second, untested read path
// for the same bytes.

func (f *fs) Create(string) (afero.File, error) { return nil, storage.ErrUnsupported }
func (f *fs) Open(string) (afero.File, error)   { return nil, storage.ErrUnsupported }
func (f *fs) OpenFile(string, int, os.FileMode) (afero.File, error) {
	return nil, storage.ErrUnsupported
}

// mapStorageErr turns a driver error into what the library expects.
//
// ⚠ ftpserverlib prints the error's text into the reply ("550 Issue during
// transfer: …", "Could not create …: …"), so what reaches the client is this
// function's answer word for word. A driver's own error carries the server's
// path (`open /srv/<storage root>/…: file name too long`); only its errno
// travels (task #238). Anything else a driver says - an object store's
// bucket and key, an SMB share's path, a remote server's own words - is the
// server's fault, answered with a request id and logged in full under it
// (serverFault, task #429).
func mapStorageErr(err error) error {
	var pathErr *iofs.PathError
	var linkErr *os.LinkError
	var errno syscall.Errno
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return os.ErrNotExist
	case errors.Is(err, storage.ErrReadOnly):
		return os.ErrPermission
	case storage.IsNameTooLong(err):
		return errNameTooLong
	case storage.IsTooLarge(err):
		return errTooLarge
	case errors.Is(err, quota.ErrFileTooLarge):
		return errOverUploadLimit
	case errors.Is(err, quota.ErrTenantQuotaExceeded):
		return fmt.Errorf("%w: tenant storage quota exceeded", ftpserver.ErrStorageExceeded)
	case errors.Is(err, quota.ErrQuotaExceeded):
		return errQuotaExceeded
	case errors.Is(err, leafname.ErrRefused):
		return fmt.Errorf("%w: %w", ftpserver.ErrFileNameNotAllowed, err)
	case errors.As(err, &pathErr):
		return pathErr.Err
	case errors.As(err, &linkErr):
		return linkErr.Err
	case errors.As(err, &errno):
		return errno
	case errors.Is(err, ftpserver.ErrStorageExceeded), errors.Is(err, ftpserver.ErrFileNameNotAllowed):
		// Already this package's own answer (errTooLarge, refuseName, …),
		// built of words of its own.
		return err
	}
	for _, own := range ownAnswers {
		if errors.Is(err, own) {
			return own
		}
	}
	return serverFault(err)
}

// ownAnswers are filex's own refusals: their words name no path and tell the
// client what happened, so the reply carries them - the sentinel itself, never
// the error around it, which may name a key or a path. ⚠ The first match wins:
// a sentinel that wraps another (ErrTakenMeanwhile wraps os.ErrExist) comes
// before it.
var ownAnswers = []error{
	storage.ErrUnsupported,
	storage.ErrUnavailable,
	storage.ErrKindConflict,
	storage.ErrTakenMeanwhile,
	storage.ErrChangedMeanwhile,
	storage.ErrMoveAcross,
	protoperm.ErrEncryptionUndecided,
	os.ErrExist,
	os.ErrPermission,
	os.ErrInvalid,
	context.Canceled,
	context.DeadlineExceeded,
}

// serverFault answers an error that is the server's own (task #429): the
// reply says it is one and carries a request id, the log carries the error
// in full under the same id, so the one line a client reports finds it. The
// API's writeInternal (handlers/server_fault.go) and the S3 gateway's
// internalError answer the same way.
func serverFault(err error) error {
	var b [8]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	slog.Warn("ftps: internal error", slog.String("request_id", id), slog.Any("err", err))
	return fmt.Errorf("internal error (request id %s)", id)
}

// errNameTooLong is a name the storage could not hold: 553, the reply FTP
// keeps for a file name that is not allowed (ftpserver.ErrFileNameNotAllowed).
var errNameTooLong = fmt.Errorf("%w: name too long", ftpserver.ErrFileNameNotAllowed)

// errTooLarge is a file larger than the storage takes (storage.IsTooLarge,
// issue #159): 552, the reply FTP keeps for "exceeded storage allocation"
// (ftpserver.ErrStorageExceeded) - a refusal of this file, not a fault to
// retry, and not the driver's text.
var errTooLarge = fmt.Errorf("%w: the file is larger than this storage takes", ftpserver.ErrStorageExceeded)

// errQuotaExceeded and errOverUploadLimit are the account's own ceilings
// (internal/quota, task #429): 552 like errTooLarge, the reply FTP keeps for
// "exceeded storage allocation", so a client stops rather than retries. Before
// 0.67 they went out as the quota package's words with the default 550.
var (
	errQuotaExceeded   = fmt.Errorf("%w: quota exceeded", ftpserver.ErrStorageExceeded)
	errOverUploadLimit = fmt.Errorf("%w: the file is larger than your per-file upload limit", ftpserver.ErrStorageExceeded)
)

// door is the rule that nothing readable is put into an end-to-end encrypted
// folder, the one every protocol asks (internal/plaindoor).
func (s *Server) door() plaindoor.Door {
	return plaindoor.Door{Store: s.cfg.Store, Resolve: s.cfg.Resolver}
}

// encryptedOnly is the door's answer as an FTP reply: 550 with the reason, in
// the account's language.
func (f *fs) encryptedOnly(err error) error {
	if err == nil {
		return nil
	}
	if !plaindoor.Refused(err) {
		slog.Warn("ftps: encrypted folder lookup failed", slog.Any("err", err))
	}
	return errors.New(plaindoor.Say(f.ctx, err))
}

// refuseName asks the one rule (internal/leafname) of the name rel would give
// an entry, before anything is written: the list's refused names - a
// backslash, a NUL, a control character, `..`, `...` - are refused on every
// door (553), so a file never exists on one surface that the next cannot open
// (task #238). A file that already has such a name is not asked: it stays
// readable, writable and removable.
func refuseName(rel string) error {
	if err := leafname.Check(path.Base(rel)); err != nil {
		return fmt.Errorf("%w: %w", ftpserver.ErrFileNameNotAllowed, err)
	}
	return nil
}
