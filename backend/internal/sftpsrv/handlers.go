package sftpsrv

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/sftp"

	"github.com/brf-tech/filex/backend/internal/acl"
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

// The SFTP verbs, mapped onto filex.
//
// The path model is the one /dav already uses and the one the S3 endpoint
// mirrors: the first segment names a STORAGE, the rest is storage-relative.
// Three protocols disagreeing about what a storage is called is how a user ends
// up unable to find, over one, the folder they made over another.
//
//	/                     the storages this caller may see
//	/photos               that storage's root
//	/photos/2026/img.jpg  an object

// ⚠ filex's own directories (trash, version history, thumbnails, the desktop
// app's open-with working area) are judged by syspath.InDir, the one list
// every surface shares. This file used to carry its own three-name copy that
// did not know `.filex-open`, so an SFTP client was shown the desktop's
// working copies beside the person's own files (2026-09-21).

// fs is one session's view of the tree. One per SFTP session, so the ACL sets
// are resolved once per storage rather than once per packet.
type fs struct {
	srv  *Server
	sess *session
	ctx  context.Context

	mu   sync.Mutex
	sets map[int64]*acl.Set
}

// handlers builds the handler set for a session.
func (s *Server) handlers(sess *session) sftp.Handlers {
	f := &fs{srv: s, sess: sess, ctx: s.ctxFor(sess), sets: map[int64]*acl.Set{}}
	return sftp.Handlers{FileGet: f, FilePut: f, FileCmd: f, FileList: f}
}

// ─────────────────────────── path resolution ───────────────────────────

// target is a resolved request path.
type target struct {
	// Storage is nil for the virtual root.
	Storage *model.Storage
	Set     *acl.Set
	// Rel is the storage-relative path, "" at a storage root.
	Rel string
}

func (t target) isRoot() bool { return t.Storage == nil }

// split turns an SFTP path into a storage name and a relative path. The path
// is the client's own first (rawPath): every request path arrives escaped, so
// the library's host-dependent Clean cannot have split a name at a backslash.
func split(p string) (string, string) {
	rest := strings.Trim(path.Clean("/"+rawPath(p)), "/")
	if rest == "" || rest == "." {
		return "", ""
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i], acl.CleanRel(rest[i+1:])
	}
	return rest, ""
}

// resolve maps a request path onto a storage and a relative path, applying the
// tenant boundary, the caller's grants and the credential's confinement.
//
// ⚠ It answers os.ErrNotExist — never a permission error — for anything the
// caller may not see. An SFTP client shows "permission denied" and "no such
// file" differently, and the first one confirms that a path exists; across
// tenants that is an existence oracle. The same rule /dav and the S3 endpoint
// follow.
func (f *fs) resolve(p string) (target, error) {
	name, rel := split(p)
	if name == "" {
		return target{}, nil // the virtual root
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
	st, set, err := f.sess.principal.FindStorage(f.ctx, f.srv.cfg.Store, name, f.aclSet)
	if err != nil {
		return target{}, noAnswer(err)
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
	s, err := f.sess.principal.ACL(f.ctx, st)
	if err != nil {
		return nil, err
	}
	f.sets[st.ID] = s
	return s, nil
}

// canRead / canDo are the two gates every verb goes through.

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
	return f.principal().HasScope(auth.VerbRead) && t.Set != nil && t.Set.CanSee(t.Rel)
}

// canRead is the door for a file's CONTENT: viewer on the path itself, never
// inherited from being on the way to a grant. canTraverse above is what lets a
// caller walk to their folder; this is what lets them open what is in it.
//
// Reading a file's bytes over SFTP IS a download, so it also needs
// files.download (internal/perm): there is no preview here to leave open.
func (f *fs) canRead(t target) bool {
	return f.principal().HasScope(auth.VerbRead) && protoperm.CanRead(t.Set, t.Rel)
}

// canDo is the door for every change: the storage is writable, no app lock
// refuses the path, and the caller may take action p there — the level it
// needs (≥editor for every mutation) AND the per-user permission.
func (f *fs) canDo(t target, p perm.Perm) bool {
	return f.principal().HasScope(protoperm.VerbFor(p)) && protoperm.CanDo(f.ctx, t.Set, t.Storage, f.srv.cfg.ACL, t.Rel, p)
}

// writeNeed is what writing t's bytes is: files.modify when something is
// there to replace, files.create when not.
func (f *fs) writeNeed(t target) perm.Perm {
	drv, err := f.driverFor(t)
	return protoperm.WriteNeed(f.ctx, drv, err, t.Rel)
}

// driverFor returns the live driver for a target.
func (f *fs) driverFor(t target) (storage.Driver, error) {
	if t.Storage == nil {
		return nil, os.ErrInvalid
	}
	return f.srv.cfg.Resolver(t.Storage.ID)
}

// visibleStorages lists the storages this session may see.
func (f *fs) visibleStorages() ([]*model.Storage, error) {
	sts, err := f.sess.principal.VisibleStorages(f.ctx, f.srv.cfg.Store, f.aclSet)
	if err != nil {
		return nil, noAnswer(err)
	}
	return sts, nil
}

// noAnswer is a question the catalogue did not answer: SSH_FX_FAILURE, never
// "no such file", which a sync client reads as deleted. The cause goes to the
// log; pkg/sftp would send its text to the client.
func noAnswer(err error) error {
	slog.Warn("sftp: storages could not be looked up", slog.Any("err", err))
	return refusal{msg: "the server cannot answer right now, try again later"}
}

// ─────────────────────────── Filelist ───────────────────────────

// Filelist serves List, Stat and Readlink.
func (f *fs) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	switch r.Method {
	case "List":
		return f.list(r.Filepath)
	case "Stat":
		return f.stat(r.Filepath)
	case "Readlink":
		// filex has no symlinks and must not invent one: a client that follows
		// a fabricated link ends up reading a different file than it asked for.
		return nil, sftp.ErrSSHFxOpUnsupported
	default:
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

// Lstat is Stat: there are no symlinks, so the two cannot differ.
func (f *fs) Lstat(r *sftp.Request) (sftp.ListerAt, error) { return f.stat(r.Filepath) }

// RealPath answers `SSH_FXP_REALPATH`.
//
// ⚠⚠ Mandatory, and mandatory to answer with an ABSOLUTE path. OpenSSH calls
// `fatal("Need cwd")` if it fails; WinSCP and FileZilla both call it on
// connect, and WinSCP uses REALPATH "/" as its keepalive — so it must also stay
// O(1) and never touch a backend. A relative answer gives clients `work/work/f`
// and a `cd ..` that never terminates.
func (f *fs) RealPath(p string) (string, error) {
	p = rawPath(p)
	if p == "" || p == "." {
		return "/", nil
	}
	clean := path.Clean("/" + strings.TrimPrefix(p, "/"))
	return clean, nil
}

func (f *fs) list(p string) (sftp.ListerAt, error) {
	t, err := f.resolve(p)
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
		return listerAt(out), nil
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
		// ⚠ FILTER, never reject. A listing that fails because one entry is
		// out of reach hides the whole directory; S3 and /dav both learned
		// this the same way.
		if !t.Set.CanSee(rel) {
			continue
		}
		out = append(out, objectInfo(o, t.Set.Effective(rel)))
	}
	return listerAt(out), nil
}

func (f *fs) stat(p string) (sftp.ListerAt, error) {
	t, err := f.resolve(p)
	if err != nil {
		return nil, err
	}
	if t.isRoot() {
		return listerAt([]os.FileInfo{rootInfo()}), nil
	}
	if !f.canTraverse(t) {
		return nil, os.ErrNotExist
	}
	if t.Rel == "" {
		return listerAt([]os.FileInfo{storageInfo(t.Storage, t.Set)}), nil
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return nil, err
	}
	// The shared read door, not the driver: an object whose bytes are still in
	// the staging area of an upload has to stat as the file it will be, or a
	// client sees a file it cannot open.
	src, err := f.srv.cfg.Body.Resolve(f.ctx, drv, t.Storage.ID, t.Rel, nil)
	if err != nil {
		return nil, mapStorageErr(err)
	}
	obj, err := src.Stat(f.ctx)
	if err != nil {
		return nil, mapStorageErr(err)
	}
	obj.Name = path.Base(t.Rel)
	return listerAt([]os.FileInfo{objectInfo(obj, t.Set.Effective(t.Rel))}), nil
}

// ─────────────────────────── Filecmd ───────────────────────────

// Filecmd serves the verbs that change the tree.
func (f *fs) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Setstat":
		// ⚠ Must succeed. Clients chmod and utime after EVERY upload; object
		// storage has no such concept, and an error here gives WinSCP a warning
		// dialog on every single file. Answering "fine" for a permission bit
		// filex does not keep is honest — the bits it reports are synthesised
		// from the ACL and were never the client's to set.
		return f.setstat(r)
	case "Rename":
		// Plain v3 RENAME must fail when the destination exists.
		return f.rename(r, false)
	case "PosixRename":
		// ⚠ This is the one that matters: every write-temp-then-rename tool
		// (rclone, backups, the desktop sync) breaks on its SECOND run without
		// an overwriting rename.
		return f.rename(r, true)
	case "Mkdir":
		return f.mkdir(r)
	case "Rmdir":
		return f.rmdir(r)
	case "Remove":
		return f.remove(r, false)
	case "Link", "Symlink":
		// ⚠ Refused rather than faked. `Symlink`'s Filepath is the ONE path the
		// library does not clean, so a link is also the one place a traversal
		// could be smuggled in — and a filesystem with no links has no such
		// question to answer.
		return sftp.ErrSSHFxOpUnsupported
	default:
		return sftp.ErrSSHFxOpUnsupported
	}
}

// PosixRename is the overwriting rename, and it has to be a METHOD.
//
// ⚠⚠ Handling "PosixRename" inside Filecmd's switch is NOT enough: the library
// dispatches posix-rename@openssh.com by asserting the handler to
// `sftp.PosixRenameFileCmder`, and without this method every posix-rename
// arrives as a plain v3 Rename — which must refuse an existing destination. The
// symptom is that rclone, backups and the desktop sync work once and fail on
// their SECOND run, when the temp-then-rename destination already exists.
// (Measured 2026-08-16: the test failed with "file already exists" while the
// switch case above was right there.)
func (f *fs) PosixRename(r *sftp.Request) error { return f.rename(r, true) }

func (f *fs) setstat(r *sftp.Request) error {
	t, err := f.resolve(r.Filepath)
	if err != nil {
		return err
	}
	if t.isRoot() {
		return sftp.ErrSSHFxPermissionDenied
	}
	// Even a no-op needs the write gate: a viewer must not be able to touch a
	// file's timestamp, and answering "fine" to everyone would say they can.
	if !f.canDo(t, perm.FilesModify) && !f.canDo(t, perm.FilesCreate) {
		return sftp.ErrSSHFxPermissionDenied
	}
	attrs := r.Attributes()
	// The one attribute filex can actually keep. `x-amz-meta-mtime` does the
	// same job on the S3 endpoint, and a sync that sets timestamps must settle
	// on both or it copies everything again on the next run.
	if r.AttrFlags().Acmodtime && attrs != nil {
		drv, derr := f.driverFor(t)
		if derr != nil {
			return nil
		}
		if toucher, ok := drv.(storage.Toucher); ok {
			mtime := time.Unix(int64(attrs.Mtime), 0).UTC()
			// A storage that refuses it is not a failed upload.
			_ = f.srv.syncer.SetMtime(f.ctx, t.Storage, drv, toucher, t.Rel, mtime)
		}
	}
	return nil
}

func (f *fs) mkdir(r *sftp.Request) error {
	t, err := f.resolve(r.Filepath)
	if err != nil {
		return err
	}
	if t.isRoot() || t.Rel == "" {
		// Creating a storage is an administrative act with a driver, a path and
		// credentials behind it; `mkdir /newthing` cannot express any of that.
		return sftp.ErrSSHFxPermissionDenied
	}
	if !f.canDo(t, perm.FilesCreate) {
		return sftp.ErrSSHFxPermissionDenied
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
		return sftp.ErrSSHFxOpUnsupported
	}
	if err := mk.Mkdir(f.ctx, t.Rel); err != nil {
		return mapStorageErr(err)
	}
	f.srv.syncer.FolderMade(f.ctx, t.Storage, t.Rel)
	return nil
}

func (f *fs) rename(r *sftp.Request, overwrite bool) error {
	src, err := f.resolve(r.Filepath)
	if err != nil {
		return err
	}
	dst, err := f.resolve(r.Target)
	if err != nil {
		return err
	}
	if src.isRoot() || dst.isRoot() || src.Rel == "" || dst.Rel == "" {
		return sftp.ErrSSHFxPermissionDenied
	}
	// ⚠ Both ends, with their own gate. A rename is a delete of one path and a
	// create of another; checking only the destination would let a caller move
	// a file OUT of a subtree they may not write.
	//
	// A new name in the same folder is files.rename, another folder
	// files.move, both at once needs both (internal/perm). An overwriting
	// rename also replaces what is at the destination, which is files.modify
	// there — the write-temp-then-rename that every sync tool does.
	for _, p := range perm.RelocateNeeds(src.Storage.ID, src.Rel, dst.Storage.ID, dst.Rel) {
		if !f.canDo(src, p) || !f.canDo(dst, p) {
			return sftp.ErrSSHFxPermissionDenied
		}
	}
	if overwrite && f.writeNeed(dst) == perm.FilesModify && !f.canDo(dst, perm.FilesModify) {
		return sftp.ErrSSHFxPermissionDenied
	}
	// A NEW name is asked of the one rule (internal/leafname); moving an item
	// into another folder under the name it already has gives it nothing new.
	if path.Base(dst.Rel) != path.Base(src.Rel) {
		if err := refuseName(dst.Rel); err != nil {
			return err
		}
	}
	if src.Storage.ID != dst.Storage.ID {
		// Across storages this is a copy plus a delete, which is an async
		// operation in filex — refusing is honest; pretending it is a rename
		// would return before any bytes had moved.
		return sftp.ErrSSHFxOpUnsupported
	}
	drv, err := f.driverFor(src)
	if err != nil {
		return err
	}
	mover, ok := drv.(storage.Mover)
	if !ok {
		return sftp.ErrSSHFxOpUnsupported
	}
	// A rename puts the source's bytes at the destination path: not where
	// they would become downloadable while they are not where they are
	// (protoperm.TreeDownloadLifted - a folder by every file below it).
	_, lifted, lerr := protoperm.TreeDownloadLifted(f.ctx, drv, src.Set, src.Rel, dst.Set, dst.Rel)
	if lerr != nil {
		return mapStorageErr(lerr)
	}
	if lifted {
		return sftp.ErrSSHFxPermissionDenied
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
		return sftp.ErrSSHFxPermissionDenied
	}
	var checks []protocolsync.Check
	if !overwrite {
		// v3 RENAME semantics: refuse an existing destination.
		//
		// ⚠ storage.StillFree, not a bare Stat of the destination: on a
		// storage that ignores case (a Windows or macOS disk), renaming
		// `Rapor.docx` to `rapor.docx` finds the source itself at the new
		// name, and a bare Stat refused the one rename that only changes the
		// case - the one WinSCP sends as a plain v3 RENAME (task #238).
		if serr := storage.StillFree(f.ctx, drv, dst.Rel, src.Rel); serr != nil {
			if errors.Is(serr, os.ErrExist) {
				return os.ErrExist
			}
			return mapStorageErr(serr)
		}
		// Asked again once the row gate is held: a rename that waited for
		// it refuses a file that landed on the name meanwhile (sec055).
		checks = append(checks, f.srv.syncer.StillFree(src.Storage, drv, dst.Rel, src.Rel))
	}
	// Nothing readable is renamed into an encrypted folder: refused here, both
	// names are as they were.
	if err := f.encryptedOnly(f.srv.door().Carried(f.ctx, src.Storage.ID, src.Rel, dst.Storage.ID, dst.Rel)); err != nil {
		return err
	}
	// Who may encrypt (internal/e2epolicy): a rename onto a key file's or a
	// `.fxe`'s name is asked as an upload of the file there would be (a
	// posix-rename onto a file replaces it, onto nothing or a folder it
	// creates one), unless it is free: a folder, a `.fxe` that stays a
	// `.fxe`, a key file that stays its own folder's
	// (protoperm.RenameEncryptionAllowed). A rule that could not be decided
	// is SSH_FX_FAILURE, not a refusal.
	switch protoperm.RenameEncryptionAllowed(f.ctx, f.srv.cfg.E2EPolicy, drv, src.Storage, src.Rel, dst.Rel) {
	case protoperm.EncryptionRefused:
		return sftp.ErrSSHFxPermissionDenied
	case protoperm.EncryptionUndecided:
		return protoperm.ErrEncryptionUndecided
	}
	// The bytes, then the rows, under the storage's row gate
	// (Syncer.Relocate, issue #201): a storage scan never sees the folder at
	// its new name while its rows still sit at the old one. Waited for on the
	// session; once held, the rename runs to its end (sec055).
	if err := f.srv.syncer.Relocate(f.ctx, src.Storage, src.Rel, dst.Rel, func(ctx context.Context) error {
		return mover.Move(ctx, src.Rel, dst.Rel)
	}, checks...); err != nil {
		return mapStorageErr(err)
	}
	return nil
}

// rmdir is RMDIR: an EMPTY folder, then remove. A folder with something in it
// answers "directory not empty" (SSH_FX_FAILURE with that message; SFTP v3
// has no code of its own for it) and a file "not a directory", and nothing
// goes to the trash (protocolsync.CheckRmdir).
func (f *fs) rmdir(r *sftp.Request) error {
	t, err := f.resolve(r.Filepath)
	if err != nil {
		return err
	}
	if t.isRoot() || t.Rel == "" {
		return sftp.ErrSSHFxPermissionDenied
	}
	if !f.canDo(t, perm.FilesDelete) {
		return sftp.ErrSSHFxPermissionDenied
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return err
	}
	switch err := protocolsync.CheckRmdir(f.ctx, drv, t.Rel); {
	case errors.Is(err, syscall.ENOTEMPTY), errors.Is(err, syscall.ENOTDIR):
		return err
	case err != nil:
		return mapStorageErr(err)
	}
	return f.remove(r, true)
}

// remove serves Remove (a file: folder false), and Rmdir once rmdir found the
// folder empty (folder true). REMOVE on a folder, empty or not, answers "is a
// directory" and removes nothing: a folder goes only by RMDIR
// (protocolsync.CheckRemoveFile).
//
// ⚠ To the TRASH, like every other surface. A delete over a protocol is still
// a delete by the owner, and "it was gone forever because I used WinSCP" is not
// a rule anyone can hold in their head.
func (f *fs) remove(r *sftp.Request, folder bool) error {
	t, err := f.resolve(r.Filepath)
	if err != nil {
		return err
	}
	if t.isRoot() || t.Rel == "" {
		return sftp.ErrSSHFxPermissionDenied
	}
	if !f.canDo(t, perm.FilesDelete) {
		return sftp.ErrSSHFxPermissionDenied
	}
	drv, err := f.driverFor(t)
	if err != nil {
		return err
	}
	if !folder {
		switch err := protocolsync.CheckRemoveFile(f.ctx, drv, t.Rel); {
		case errors.Is(err, syscall.EISDIR):
			return err
		case err != nil:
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
		if !f.canDo(t, perm.FilesPurge) {
			return sftp.ErrSSHFxPermissionDenied
		}
		del, ok := drv.(storage.Deleter)
		if !ok {
			return sftp.ErrSSHFxOpUnsupported
		}
		if err := f.srv.syncer.Purge(f.ctx, t.Storage, t.Rel, func(ctx context.Context) error {
			if derr := del.Delete(ctx, t.Rel); derr != nil && !storage.Gone(derr) {
				return derr
			}
			return nil
		}); err != nil {
			return mapStorageErr(err)
		}
		return nil
	default:
		return mapStorageErr(terr)
	}
}

// ─────────────────────────── errors ───────────────────────────

// mapStorageErr turns a driver error into the SFTP status a client can act on.
func mapStorageErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return os.ErrNotExist
	case errors.Is(err, storage.ErrReadOnly):
		return sftp.ErrSSHFxPermissionDenied
	case errors.Is(err, storage.ErrUnsupported):
		return sftp.ErrSSHFxOpUnsupported
	case errors.Is(err, io.EOF):
		return io.EOF
	case storage.IsNameTooLong(err):
		return refusal{msg: "name too long"}
	case storage.IsTooLarge(err):
		return refusal{msg: tooLargeMsg}
	case errors.Is(err, quota.ErrFileTooLarge):
		return refusal{msg: overUploadLimitMsg}
	case errors.Is(err, quota.ErrTenantQuotaExceeded):
		return refusal{msg: "tenant storage quota exceeded"}
	case errors.Is(err, quota.ErrQuotaExceeded):
		return refusal{msg: quotaMsg}
	case errors.Is(err, leafname.ErrRefused):
		return refusal{msg: err.Error()}
	default:
		return sftp.ErrSSHFxFailure
	}
}

// refusal is a request this server refused for a reason the client can act
// on: a name it refused (internal/leafname), one the storage could not hold,
// a file larger than the storage takes. SFTP v3, the version every client
// speaks, has no status for any of them, so it is SSH_FX_FAILURE with the
// reason as the status message every client shows ("a name cannot contain /
// or \", "name too long", tooLargeMsg). ⚠ Never the driver's own text,
// which carries the server's path (`open /srv/<storage root>/…: file name
// too long`) or the store's own words.
type refusal struct{ msg string }

func (e refusal) Error() string { return e.msg }

// door is the rule that nothing readable is put into an end-to-end encrypted
// folder, the one every protocol asks (internal/plaindoor).
func (s *Server) door() plaindoor.Door {
	return plaindoor.Door{Store: s.cfg.Store, Resolve: s.cfg.Resolver}
}

// encryptedOnly is the door's answer as an SFTP status: a refusal is
// SSH_FX_PERMISSION_DENIED and "nobody could tell" SSH_FX_FAILURE, each with
// the reason, in the account's language, as the status message.
func (f *fs) encryptedOnly(err error) error {
	switch {
	case err == nil:
		return nil
	case plaindoor.Refused(err):
		return denied{plaindoor.Say(f.ctx, err)}
	}
	slog.Warn("sftp: encrypted folder lookup failed", slog.Any("err", err))
	return refusal{msg: plaindoor.Say(f.ctx, err)}
}

// denied is SSH_FX_PERMISSION_DENIED with the reason as its message.
type denied struct{ msg string }

func (e denied) Error() string { return e.msg }
func (e denied) Unwrap() error { return sftp.ErrSSHFxPermissionDenied }

// tooLargeMsg is a file the storage will not take for its size
// (storage.IsTooLarge: an object store's EntityTooLarge, a FAT32 disk's
// 4 GiB): the client's to change, not a failure to retry (issue #159).
const tooLargeMsg = "the file is larger than this storage takes"

// quotaMsg and overUploadLimitMsg are the account's own ceilings
// (internal/quota, task #429). SFTP v3 has no status for a quota
// (SSH_FX_QUOTA_EXCEEDED is version 5's, and pkg/sftp speaks 3), so the best
// answer v3 has is SSH_FX_FAILURE with the reason as its message, as for a
// file the storage will not take. Before 0.67 the message was the quota
// package's own words ("quota: exceeded"), and a failure to read the usage
// went out with the database's.
const (
	quotaMsg           = "quota exceeded"
	overUploadLimitMsg = "the file is larger than your per-file upload limit"
)

// refuseName asks the one rule (internal/leafname) of the name rel would give
// an entry, before anything is written: the list's refused names - a
// backslash, a NUL, a control character, `..`, `...` - are refused on every
// door, so a file never exists on one surface that the next cannot open
// (task #238). A file that already has such a name is not asked: it stays
// readable, writable and removable.
func refuseName(rel string) error {
	if err := leafname.Check(path.Base(rel)); err != nil {
		return refusal{msg: err.Error()}
	}
	return nil
}

// principalOf is a small accessor used by the file handles.
func (f *fs) principal() *protocolauth.Principal { return f.sess.principal }

// StatVFS answers `statvfs@openssh.com`: `sftp df`, WinSCP's free-space
// indicator and the size of a drive Mountain Duck or SFTP Drive maps.
//
// The figures are internal/space's, the ones every surface gives: inside a
// storage, the storage's own disk; at the root, the storages added up (a
// client that maps the server as a drive asks about the root); either capped by
// the account's quota. Only a location nothing could measure gets the
// stand-in, a large empty disk: zero blocks make WinSCP show a full disk and
// refuse to start the transfer.
func (f *fs) StatVFS(r *sftp.Request) (*sftp.StatVFS, error) {
	const blockSize = 4096
	t, err := f.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	var fig space.Figures
	if t.isRoot() {
		sts, err := f.visibleStorages()
		if err != nil {
			return nil, err
		}
		fig = f.srv.cfg.Space.Root(f.ctx, sts)
	} else {
		fig = f.srv.cfg.Space.Storage(f.ctx, t.Storage, t.Rel)
	}
	blocks, bfree, bavail := fig.OrStandIn().Blocks(blockSize)
	return &sftp.StatVFS{
		Bsize:   blockSize,
		Frsize:  blockSize,
		Blocks:  blocks,
		Bfree:   bfree,
		Bavail:  bavail,
		Files:   1 << 30,
		Ffree:   1 << 30,
		Favail:  1 << 30,
		Namemax: 255,
	}, nil
}
