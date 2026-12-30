package handlers

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/trash"
)

// A door that is given a FOLDER and writes many files into it asks each file's
// own path, not only the folder: a role's part for some folders or names, a
// blocked file type and create versus modify are all answers about the path a
// file lands at.

// memberRefusal is why the caller may not write one member of an archive at
// target: "" when they may, else the reason its entry in `skipped` carries.
// It is verdictOf, the question an upload to target is asked; there is
// whether something is at target (files.modify) or not (files.create), and is
// asked only when the two are answered differently. set is the caller's on the
// storage, loaded once for the extraction, so ten thousand members ask the
// database nothing, and the storage nothing either for an account that may do
// both.
func memberRefusal(set *acl.Set, target string, there func() bool) string {
	target = strings.Trim(target, "/")
	v, over := verdictOf(set, target, perm.FilesCreate), verdictOf(set, target, perm.FilesModify)
	if v.ok != over.ok && there() {
		v = over
	}
	switch {
	case v.ok:
		return ""
	case v.blockedExt != "":
		return skipBlockedType
	}
	return skipNoPermission
}

// folderRefusal is memberRefusal for a folder of an archive: files.create, and
// nothing for one that is there already, which is not made.
func folderRefusal(set *acl.Set, target string, there func() bool) string {
	v := verdictOf(set, strings.Trim(target, "/"), perm.FilesCreate)
	if v.ok || there() {
		return ""
	}
	if v.blockedExt != "" {
		return skipBlockedType
	}
	return skipNoPermission
}

// refusal is a change of a folder that is refused: why, where, and on which
// storage. The zero value is no refusal.
type refusal struct {
	refused   bool
	v         permVerdict
	at        string
	storageID int64
	ownRoot   bool // at is the folder the caller is confined to
}

const errOwnRoot = "this is the folder your access is limited to: name a file or folder in it"

// ownRootRefusal refuses the folder a `root:` token is confined to as a thing
// to delete, move, rename or put something in the place of. An empty path
// means that folder to such a caller, so a delete whose path was left out took
// everything in it (task #377); and what lands on it lands beside it, outside.
func ownRootRefusal(ctx context.Context, store db.Store, storageID int64, rels ...string) (refusal, error) {
	root, ok := confine.CallerRoot(ctx)
	if !ok || root.Rel == "" {
		return refusal{}, nil
	}
	for _, rel := range rels {
		if acl.CleanRel(rel) != root.Rel {
			continue
		}
		s, err := store.GetStorage(ctx, storageID)
		if err != nil {
			return refusal{}, err
		}
		if s != nil && s.Name == root.Adapter {
			return refusal{refused: true, ownRoot: true, at: root.Rel, storageID: storageID}, nil
		}
	}
	return refusal{}, nil
}

func refusalOf(k protoperm.Refusal, storageID int64) refusal {
	if !k.Refused() {
		return refusal{}
	}
	return refusal{refused: true, v: verdictOf(k.Set, k.At, k.Lacks), at: k.At, storageID: storageID}
}

// landingRefusal asks needs where a copied, moved or renamed item lands: at
// dst itself and, for a folder, at every file's place below it; and of a move
// or a rename, at the place of everything that leaves src
// (protoperm.TreeLandingRefused).
// An app lock is not asked here: the door asked writegate, and an item that
// lands beside a frozen name does not touch it.
func landingRefusal(ctx context.Context, resolver *acl.Resolver, store db.Store, drvFor func(int64) (storage.Driver, error), srcID int64, src string, dstID int64, dst string, copied bool, needs ...perm.Perm) (refusal, error) {
	if ref, err := ownRootRefusal(ctx, store, dstID, dst); err != nil || ref.refused {
		return ref, err
	}
	if !copied {
		if ref, err := ownRootRefusal(ctx, store, srcID, src); err != nil || ref.refused {
			return ref, err
		}
	}
	if resolver == nil {
		return refusal{}, nil
	}
	dstSet, err := callerSetOn(ctx, resolver, store, dstID)
	if err != nil {
		return refusal{}, err
	}
	srcSet := dstSet
	if srcID != dstID {
		if srcSet, err = callerSetOn(ctx, resolver, store, srcID); err != nil {
			return refusal{}, err
		}
	}
	drv, err := drvFor(srcID)
	if err != nil {
		return refusal{}, err
	}
	return landingOn(ctx, drv, srcSet, srcID, src, dstSet, dstID, dst, copied, needs...)
}

// landingOn is landingRefusal with the sets and the source's driver in hand.
func landingOn(ctx context.Context, drv storage.Driver, srcSet *acl.Set, srcID int64, src string, dstSet *acl.Set, dstID int64, dst string, copied bool, needs ...perm.Perm) (refusal, error) {
	src, dst = acl.CleanRel(src), acl.CleanRel(dst)
	for _, p := range needs {
		if !dstSet.CanIgnoringLocks(dst, p) {
			return refusalOf(protoperm.Refusal{Set: dstSet, At: dst, Lacks: p}, dstID), nil
		}
	}
	k, err := protoperm.TreeLandingRefused(ctx, drv, srcSet, src, dstSet, dst, copied, needs...)
	id := dstID
	if k.Set == srcSet {
		id = srcID
	}
	return refusalOf(k, id), err
}

// refuseLanding is landingRefusal for an explorer door, with the answer
// written. It reports true when it refused.
func refuseLanding(w http.ResponseWriter, r *http.Request, resolver *acl.Resolver, store db.Store, drvFor func(int64) (storage.Driver, error), srcID int64, src string, dstID int64, dst string, copied bool, needs ...perm.Perm) bool {
	ref, err := landingRefusal(r.Context(), resolver, store, drvFor, srcID, src, dstID, dst, copied, needs...)
	return writeRefusal(w, r, ref, err)
}

// removalRefusal asks files.delete of everything in the folder rel, which a
// delete takes along (protoperm.TreeRefused). rel itself is the door's to ask.
func removalRefusal(ctx context.Context, resolver *acl.Resolver, store db.Store, drvFor func(int64) (storage.Driver, error), storageID int64, rel string) (refusal, error) {
	if ref, err := ownRootRefusal(ctx, store, storageID, rel); err != nil || ref.refused {
		return ref, err
	}
	if resolver == nil {
		return refusal{}, nil
	}
	set, err := callerSetOn(ctx, resolver, store, storageID)
	if err != nil {
		return refusal{}, err
	}
	drv, err := drvFor(storageID)
	if err != nil {
		return refusal{}, err
	}
	k, err := protoperm.TreeRefused(ctx, drv, set, acl.CleanRel(rel), perm.FilesDelete)
	return refusalOf(k, storageID), err
}

// refuseRemoval is removalRefusal for an explorer door, with the answer
// written. It reports true when it refused.
func refuseRemoval(w http.ResponseWriter, r *http.Request, resolver *acl.Resolver, store db.Store, drvFor func(int64) (storage.Driver, error), storageID int64, rel string) bool {
	ref, err := removalRefusal(r.Context(), resolver, store, drvFor, storageID, rel)
	return writeRefusal(w, r, ref, err)
}

// writeRefusal answers the request with ref, or with a 500 when the question
// could not be asked, and reports whether it answered.
func writeRefusal(w http.ResponseWriter, r *http.Request, ref refusal, err error) bool {
	if err != nil {
		writeInternal(w, r, "landing rule", err)
		return true
	}
	if !ref.refused {
		return false
	}
	if ref.ownRoot {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errOwnRoot})
		return true
	}
	if !ref.v.WritePerm(w, r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission: " + ref.at})
	}
	return true
}

// restoreRefusal asks files.create where a trash entry goes back to: at place
// and, for a folder, for everything in it (protoperm.TreeRestoreRefused). set
// is the caller's on the storage.
func restoreRefusal(ctx context.Context, drv storage.Driver, set *acl.Set, node *model.Node, orig, place string) (refusal, error) {
	set, place = set.ForTrashed(orig, node.Path), acl.CleanRel(place)
	if !set.CanIgnoringLocks(place, perm.FilesCreate) {
		return refusalOf(protoperm.Refusal{Set: set, At: place, Lacks: perm.FilesCreate}, node.StorageID), nil
	}
	if node.Type != model.NodeTypeDirectory {
		return refusal{}, nil
	}
	k, err := protoperm.TreeRestoreRefused(ctx, drv, set, storage.AsMade(ctx, drv, acl.CleanRel(node.Path)), place)
	return refusalOf(k, node.StorageID), err
}

// JobGuard is the rule of this file for the operations worker
// (ops.Service.SetPermissionGuard). The door asked it before it queued the
// job; a file put into the folder since, or a right taken away since, is only
// seen when the job's turn comes. It answers as the account the job runs for,
// whose sets are read once per run.
func JobGuard(resolver *acl.Resolver, store db.Store, drvFor func(int64) (storage.Driver, error)) func(ctx context.Context, op *ops.Op) func(src, dst string) error {
	return func(ctx context.Context, op *ops.Op) func(src, dst string) error {
		srcID, dstID := op.StorageID, op.DestStorageID
		if dstID == 0 || (op.Kind != ops.OpCopy && op.Kind != ops.OpMove) {
			dstID = srcID
		}
		type asked struct {
			src, dst *acl.Set
			drv      storage.Driver
		}
		load := sync.OnceValues(func() (a asked, err error) {
			u, err := store.GetUser(ctx, *op.ActorID)
			if err != nil {
				return a, err
			}
			if u == nil {
				return a, errNoCallerSet
			}
			uctx := auth.WithUser(ctx, u)
			if a.src, err = callerSetOn(uctx, resolver, store, srcID); err != nil {
				return a, err
			}
			a.dst = a.src
			if dstID != srcID {
				if a.dst, err = callerSetOn(uctx, resolver, store, dstID); err != nil {
					return a, err
				}
			}
			a.drv, err = drvFor(srcID)
			return a, err
		})
		return func(src, dst string) error {
			a, err := load()
			if err != nil {
				return fmt.Errorf("%w: %w", errNoCallerSet, err)
			}
			ref, name, err := jobRefusal(ctx, store, op.Kind, a.drv, a.src, srcID, src, a.dst, dstID, dst)
			if err != nil || !ref.refused {
				return err
			}
			return apierr.New("job_item_denied", apierr.Params{"name": path.Base(name)},
				fmt.Errorf("access denied: the account lacks the %s permission on %s", ref.v.p, ref.at))
		}
	}
}

// jobRefusal is JobGuard's question for one item; name is the item's path.
func jobRefusal(ctx context.Context, store db.Store, kind string, drv storage.Driver, srcSet *acl.Set, srcID int64, src string, dstSet *acl.Set, dstID int64, dst string) (ref refusal, name string, err error) {
	if kind == ops.OpRestore {
		id, err := strconv.ParseInt(src, 10, 64)
		if err != nil {
			return ref, src, err
		}
		n, err := store.GetNode(ctx, id)
		if err != nil || n == nil || n.StorageID != srcID || n.DeletedAt == nil {
			return ref, src, nil // the restore says what became of it
		}
		orig, known := trash.OriginalPath(n)
		if !known {
			return ref, src, nil
		}
		ref, err = restoreRefusal(ctx, drv, srcSet, n, orig, storage.AsMade(ctx, drv, orig))
		return ref, orig, err
	}
	src, dst = bareRel(src), bareRel(dst)
	atSource := func(needs ...perm.Perm) bool {
		for _, p := range needs {
			if !srcSet.CanIgnoringLocks(src, p) {
				ref = refusalOf(protoperm.Refusal{Set: srcSet, At: src, Lacks: p}, srcID)
				return true
			}
		}
		return false
	}
	need := perm.FilesCreate
	switch kind {
	case ops.OpDelete:
		if atSource(perm.FilesDelete) {
			return ref, src, nil
		}
		k, err := protoperm.TreeRefused(ctx, drv, srcSet, src, perm.FilesDelete)
		return refusalOf(k, srcID), src, err
	case ops.OpMove:
		need = perm.FilesMove
	case ops.OpRename, ops.OpRenameBatch:
		need = perm.FilesRename
	}
	copied := kind == ops.OpCopy
	if !copied && atSource(need) {
		return ref, src, nil
	}
	at, lifted, err := protoperm.TreeDownloadLifted(ctx, drv, srcSet, src, dstSet, dst)
	if err != nil {
		return ref, src, err
	}
	if lifted {
		return refusalOf(protoperm.Refusal{Set: srcSet, At: at, Lacks: perm.FilesDownload}, srcID), src, nil
	}
	ref, err = landingOn(ctx, drv, srcSet, srcID, src, dstSet, dstID, dst, copied, need)
	return ref, src, err
}
