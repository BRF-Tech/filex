// Package protoperm is the one place the protocol front ends (ftpsrv, sftpsrv,
// nfssrv, dav, s3api) ask per-user permissions (package perm) about a path.
//
// Each protocol owns the shape of its refusal — NoSuchFile, 550, EACCES,
// AccessDenied — and none of them owns the question. Written once per
// protocol, the question drifted before it was ever asked: one front end
// checked the level and forgot the permission, another the lock. Here it is
// the level, the lock and the permission, in one call.
package protoperm

import (
	"context"
	"errors"
	"path"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// CanRead is the door for a file's CONTENT over a protocol: viewer on the
// path itself (never inherited from being on the way to a grant — that is
// acl.Set.CanSee's traversal), AND files.download, because reading a file's
// bytes over a protocol IS a download: there is no preview to leave open.
func CanRead(set *acl.Set, rel string) bool {
	return set != nil && set.Effective(rel) >= acl.LevelViewer && set.AllowsAt(rel, perm.FilesDownload)
}

// DownloadLifted reports whether putting the bytes at src (on srcSet's
// storage) at dst (on dstSet's storage, the same caller's set) would make them
// downloadable where they are not: CanRead refuses src and allows dst.
//
// A copy, a move, a rename, an extraction or a derived file that lands its
// bytes somewhere else is refused when this says yes, on every door - so a
// role's part that says no to files.download on some paths or some names is
// not undone by putting the file at another path or under another name. A
// copy or a move that stays where download is refused, and one by an account
// whose files.download is the same on every path, is untouched.
func DownloadLifted(srcSet *acl.Set, src string, dstSet *acl.Set, dst string) bool {
	return !CanRead(srcSet, src) && CanRead(dstSet, dst)
}

// TreeDownloadLifted is DownloadLifted for a whole item: src itself and, when
// src is a folder on drv (the source's driver), every file below it, each at
// its own place below dst. at is the source path that would be lifted - src,
// or the first file below it - for the refusal to name.
//
// It walks the folder only when the caller's files.download can answer
// differently from path to path (a role's part limited to some storages,
// folders or names, perm.Result.VariesByFolder): otherwise every path answers
// alike, the level a copy or a move already asked is at least viewer at both
// ends, and nothing can be lifted. A folder that cannot be walked is an error,
// which the door answers as its own failure.
func TreeDownloadLifted(ctx context.Context, drv storage.Driver, srcSet *acl.Set, src string, dstSet *acl.Set, dst string) (at string, lifted bool, err error) {
	if DownloadLifted(srcSet, src, dstSet, dst) {
		return src, true, nil
	}
	if (!downloadVaries(srcSet) && !downloadVaries(dstSet)) || drv == nil {
		return "", false, nil
	}
	st, err := drv.Stat(ctx, src)
	if err != nil || st.Kind != storage.KindDirectory {
		return "", false, nil
	}
	files, err := sharezip.CollectFiles(ctx, drv, src)
	if err != nil {
		return "", false, err
	}
	for _, f := range files {
		from := path.Join(src, f.Rel)
		if DownloadLifted(srcSet, from, dstSet, path.Join(dst, f.Rel)) {
			return from, true, nil
		}
	}
	return "", false, nil
}

// Refusal is the first path a folder's change was refused at, the permission
// it lacks there and the set that said so (the source's or the destination's).
// The zero value refuses nothing.
type Refusal struct {
	Set   *acl.Set
	At    string
	Lacks perm.Perm
}

// Refused reports whether there is a refusal.
func (r Refusal) Refused() bool { return r.Lacks != "" }

// TreeLandingRefused asks, for a folder src on drv (the source's driver) that
// a copy, a move or a rename puts at dst, the caller's right to write every
// file below it at its own place below dst.
//
// src and dst themselves are the door's to ask, before this: a door that asks
// only the folders lets a role's part for some folders or names (or a file
// type it blocks) be stepped over by what is inside.
//
// copied: every file is a new one, so each is asked in full, as an upload of
// it would be. Otherwise everything below src leaves its place, so each file
// and folder is asked there too (TreeRefused); a file of a blocked type is
// there already and may change place under its name.
//
// It walks only when the answer can differ below the folder. App locks are not
// asked here (writegate is).
func TreeLandingRefused(ctx context.Context, drv storage.Driver, srcSet *acl.Set, src string, dstSet *acl.Set, dst string, copied bool, needs ...perm.Perm) (Refusal, error) {
	blocks := copied && blocksTypes(dstSet)
	if !blocks && !varies(dstSet, needs) && (copied || !varies(srcSet, needs)) {
		return Refusal{}, nil
	}
	files, dirs, err := below(ctx, drv, src)
	if err != nil {
		return Refusal{}, err
	}
	if !copied {
		if r := firstHeld(srcSet, src, append(dirs, files...), needs); r.Refused() {
			return r, nil
		}
	}
	for _, rel := range files {
		to := path.Join(dst, rel)
		for _, p := range needs {
			ok := dstSet.CanIgnoringLocks(to, p)
			if !ok && !copied && srcSet.BlockedExtension(path.Join(src, rel)) != "" {
				ok = holds(dstSet, to, p)
			}
			if !ok {
				return Refusal{Set: dstSet, At: to, Lacks: p}, nil
			}
		}
	}
	return Refusal{}, nil
}

// TreeRefused asks needs of everything below the folder rel, where it stands:
// a delete, a move or a rename of a folder takes what is in it along, so a
// role's part that keeps a subfolder or a name inside in its place holds for
// the folder around it too. rel itself is the door's to ask. A file type the
// role blocks is no reason here: what is there may leave.
func TreeRefused(ctx context.Context, drv storage.Driver, set *acl.Set, rel string, needs ...perm.Perm) (Refusal, error) {
	if !varies(set, needs) {
		return Refusal{}, nil
	}
	files, dirs, err := below(ctx, drv, rel)
	if err != nil {
		return Refusal{}, err
	}
	return firstHeld(set, rel, append(dirs, files...), needs), nil
}

// TreeRestoreRefused asks, for a folder at key in the trash that a restore
// puts at place, files.create for every file and folder below it where it goes
// back to. set is the caller's as acl.Set.ForTrashed gives it. A blocked file
// type is not asked: the file was there before.
func TreeRestoreRefused(ctx context.Context, drv storage.Driver, set *acl.Set, key, place string) (Refusal, error) {
	needs := []perm.Perm{perm.FilesCreate}
	if !varies(set, needs) {
		return Refusal{}, nil
	}
	files, dirs, err := below(ctx, drv, key)
	if err != nil {
		return Refusal{}, err
	}
	return firstHeld(set, place, append(dirs, files...), needs), nil
}

// firstHeld is the first of rels, below root, where set lacks one of needs.
func firstHeld(set *acl.Set, root string, rels []string, needs []perm.Perm) Refusal {
	for _, rel := range rels {
		for _, p := range needs {
			if at := path.Join(root, rel); !holds(set, at, p) {
				return Refusal{Set: set, At: at, Lacks: p}
			}
		}
	}
	return Refusal{}
}

// holds is acl.Set.CanIgnoringLocks without the blocked file types.
func holds(set *acl.Set, rel string, p perm.Perm) bool {
	return set.EffectiveIgnoringLocks(rel) >= acl.NeedLevel(p) && set.AllowsAt(rel, p)
}

// below lists what is in the folder root, relative to it: every file, and
// every folder, the empty ones included. Nothing for a file, and for what is
// not there. A folder that cannot be read is an error, never an empty one.
func below(ctx context.Context, drv storage.Driver, root string) (files, dirs []string, err error) {
	if drv == nil {
		return nil, nil, nil
	}
	st, err := drv.Stat(ctx, root)
	switch {
	case storage.Gone(err):
		return nil, nil, nil
	case err != nil:
		return nil, nil, err
	case st.Kind != storage.KindDirectory:
		return nil, nil, nil
	}
	held, empty, err := sharezip.CollectTree(ctx, drv, root)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{"": true, ".": true}
	folder := func(rel string) {
		for ; !seen[rel]; rel = path.Dir(rel) {
			seen[rel] = true
			dirs = append(dirs, rel)
		}
	}
	for _, f := range held {
		files = append(files, f.Rel)
		folder(path.Dir(f.Rel))
	}
	for _, f := range empty {
		folder(f.Rel)
	}
	return files, dirs, nil
}

// varies reports whether one of needs can be answered differently for what is
// inside a folder than for the folder. (A level cannot: grants only add.)
func varies(set *acl.Set, needs []perm.Perm) bool {
	res := set.Perms()
	if res == nil {
		return false
	}
	for _, p := range needs {
		if res.VariesByFolder().Has(p) {
			return true
		}
	}
	return false
}

// blocksTypes reports whether set's role blocks file types.
func blocksTypes(set *acl.Set) bool {
	res := set.Perms()
	return res != nil && len(res.Settings.BlockedExtensions) > 0
}

// downloadVaries reports whether set's files.download can differ by path.
func downloadVaries(set *acl.Set) bool {
	p := set.Perms()
	return p != nil && p.VariesByFolder().Has(perm.FilesDownload)
}

// CanDo is the door for every change: the storage exists and is writable, no
// app lock refuses the path (read through resolver, so a freeze taken a
// second ago counts), and the caller may take action p there — the level it
// needs (≥editor for every mutation) AND the per-user permission, blocked
// file types included.
func CanDo(ctx context.Context, set *acl.Set, st *model.Storage, resolver *acl.Resolver, rel string, p perm.Perm) bool {
	if st == nil || st.ReadOnly || writegate.RefusesMounted(resolver.Locks(ctx, st.ID), rel) {
		return false
	}
	return set != nil && set.Can(rel, p)
}

// VerbFor is the API-token verb (auth.VerbRead / VerbWrite / VerbDelete) the
// action p needs when the credential behind a protocol session is an API
// token used as the password: reading content is `read`, removing to the
// trash or for good is `delete`, every other change is `write` — the same
// split /dav, /api/files and /api/ai make. A password or a public key carries
// every verb (protocolauth.Principal.HasScope), so it changes nothing there.
//
// ⚠ One mapping, asked by every protocol front end inside its canRead/canDo:
// a front end that checks the permission and forgets the verb hands a
// read-only token the right to delete (the gap #112 closed).
func VerbFor(p perm.Perm) string {
	switch p {
	case perm.FilesDownload:
		return auth.VerbRead
	case perm.FilesDelete, perm.FilesPurge:
		return auth.VerbDelete
	default:
		return auth.VerbWrite
	}
}

// WriteNeed is what writing rel's bytes is: files.modify when something is
// there to replace, files.create when not. A driver that cannot be reached
// answers files.create — the stricter of the two is not implied, but the
// write will fail on the driver anyway.
func WriteNeed(ctx context.Context, drv storage.Driver, err error, rel string) perm.Perm {
	if err == nil && drv != nil {
		if _, serr := drv.Stat(ctx, rel); serr == nil {
			return perm.FilesModify
		}
	}
	return perm.FilesCreate
}

// EncryptionAnswer is what EncryptionAllowed found out.
type EncryptionAnswer int

const (
	// EncryptionOK: the write goes ahead — its name encrypts nothing, a file
	// is there to rewrite, or the rule said yes.
	EncryptionOK EncryptionAnswer = iota
	// EncryptionRefused: the rule said no. The door answers its own
	// "permission denied".
	EncryptionRefused
	// EncryptionUndecided: the rule could not be decided — a lookup behind it
	// failed, and that was logged. The door answers its own server failure:
	// a broken store must not read as the policy doing its job, to the client
	// or to the operator.
	EncryptionUndecided
)

// ErrEncryptionUndecided is what a door gives its library for
// EncryptionUndecided where the library turns errors into codes. pkg/sftp
// answers it as SSH_FX_FAILURE, and go-nfs a RENAME's as NFS3ERR_IO.
// ftpserverlib answers any error opening an upload or renaming as 550, and
// go-nfs any error of a CREATE as NFS3ERR_ACCES, so there its words — and the
// log line — are what tell it from a refusal. The HTTP doors answer with the
// same words (e2epolicy.ErrUndecided).
var ErrEncryptionUndecided = e2epolicy.ErrUndecided

// EncryptionAllowed is who may encrypt (internal/e2epolicy) at a protocol
// door about to write a FILE at rel on drv, st's driver: an upload's open, a
// PUT, a CREATE, the destination of a copy, and of a rename onto the name
// that is not free (RenameEncryptionAllowed: a folder, a `.fxe` that stays a
// `.fxe` and a key file that stays its own folder's are). Creating an
// encrypted folder's key file (`.filex-e2e.json`) or a `.fxe` needs the
// service provider's ceiling, the tenant's policy and files.encrypt there —
// and under the approval policy an approval, which this spends. A storage it
// cannot see is refused.
//
// Whether the write creates the file is decided here, for every door: it does
// unless a FILE is at rel (e2epolicy.FileThere). A folder with the name is not
// the file — a copy onto it replaces the folder with one, an object store
// keeps the file beside the folder (a prefix and an object of one name) — and
// a Stat that fails for any reason, or no driver to ask, counts as a create
// too: "could not look" is not "it is there". Only a file that is there is a
// rewrite (a password change, a key-slot update), and free. A door's own
// files.create/modify question (WriteNeed) reads a folder as "something to
// replace", so it is not this one.
//
// Every other name is EncryptionOK without a lookup, and so is an unwired
// service (a server with no store to build the rule from).
//
// ⚠ Ask it once per write. Under the approval policy the question spends the
// approval, and a second one for the same write would find it spent.
func EncryptionAllowed(ctx context.Context, svc *e2epolicy.Service, drv storage.Driver, st *model.Storage, rel string) EncryptionAnswer {
	if svc == nil || !e2epolicy.IsEncryptionName(rel) || e2epolicy.FileThere(ctx, drv, rel) {
		return EncryptionOK
	}
	// An undecided rule is logged there, with who and where but not the
	// path (e2epolicy.DoorError, as the HTTP doors log it).
	u := auth.UserFrom(ctx)
	switch err := e2epolicy.DoorError(u, st, svc.CheckCreate(ctx, u, st, rel)); {
	case err == nil:
		return EncryptionOK
	case errors.Is(err, e2epolicy.ErrRefused):
		return EncryptionRefused
	}
	return EncryptionUndecided
}

// RenameEncryptionAllowed is EncryptionAllowed for a rename or a move of src
// to dst on drv, st's driver — a protocol renames within one storage:
// WebDAV's MOVE, SFTP's rename and posix-rename, FTPS's RNFR/RNTO, NFS's
// RENAME.
//
// Landing on a key file's or a `.fxe`'s name encrypts as surely as creating
// one (operator decisions 2026-09-30 and 2026-10-03): upload rapor.bin, rename
// it rapor.bin.fxe. So such a rename is asked exactly as a write of the file
// at dst: a file there is replaced — a rewrite, free — and nothing or a folder
// there is a create. The rename is EncryptionOK with no question when it
// carries what is encrypted already (e2epolicy.RelocationEncrypts, the rule
// the HTTP doors ask too): a folder under any name, a `.fxe` that stays a
// `.fxe`, a key file that stays its own folder's.
func RenameEncryptionAllowed(ctx context.Context, svc *e2epolicy.Service, drv storage.Driver, st *model.Storage, src, dst string) EncryptionAnswer {
	if svc == nil || !e2epolicy.RelocationEncrypts(ctx, drv, src, dst, true) {
		return EncryptionOK
	}
	return EncryptionAllowed(ctx, svc, drv, st, dst)
}

// CopyEncryptionAllowed is EncryptionAllowed for a COPY of src (on
// srcStorageID, srcDrv its driver) to dst on dstDrv, st's driver: a WebDAV
// COPY, a protocol's only copy (operator decision 2026-10-03: a copy of an
// encrypted folder or of a `.fxe` is a new encryption where it lands; a
// rename and a move are not, RenameEncryptionAllowed).
//
// A file is asked as a write of the file at dst (EncryptionAllowed): onto a
// file there it is a rewrite, free (⚠ the honest limit: a `.fxe` or a key file
// that exists can be overwritten with any bytes); onto nothing or a folder it
// creates the name. A folder is asked by what it holds
// (e2epolicy.Service.CheckCopy): one that holds a key file or a `.fxe`
// anywhere below it is a new encrypted folder at dst. Ask it once per COPY.
func CopyEncryptionAllowed(ctx context.Context, svc *e2epolicy.Service, srcDrv storage.Driver, srcStorageID int64, src string, dstDrv storage.Driver, st *model.Storage, dst string) EncryptionAnswer {
	if svc == nil {
		return EncryptionOK
	}
	u := auth.UserFrom(ctx)
	isDir, err := svc.SourceIsFolder(ctx, srcStorageID, srcDrv, src)
	if err != nil {
		_ = e2epolicy.DoorError(u, st, err)
		return EncryptionUndecided
	}
	if !isDir {
		return EncryptionAllowed(ctx, svc, dstDrv, st, dst)
	}
	switch err := e2epolicy.DoorError(u, st, svc.CheckCopy(ctx, u, st, dst, srcStorageID, src, true)); {
	case err == nil:
		return EncryptionOK
	case errors.Is(err, e2epolicy.ErrRefused):
		return EncryptionRefused
	}
	return EncryptionUndecided
}

// EncryptionPolicy is the rule a protocol server asks (EncryptionAllowed): the
// router's own, svc, when it was handed one — otherwise one built over the
// server's store, its ACL resolver and its tenancy, as BuildRouter builds
// it, the e2e_request.use row of an approval it spends included. So a server
// whose wiring forgot the rule still enforces it, under every policy, and
// still records what it spends: what it loses is only the shared instance.
// It is nil only with no store to build from. (It also loses the storage's
// own answer to "is this folder new": the catalogue alone says.)
func EncryptionPolicy(svc *e2epolicy.Service, store db.Store, aclR *acl.Resolver, multiTenant bool) *e2epolicy.Service {
	if svc != nil || store == nil {
		return svc
	}
	return e2epolicy.New(e2epolicy.Options{
		Store: store, ACL: aclR, MultiTenant: multiTenant,
		OnUse: e2epolicy.UseRecorder(store),
	})
}
