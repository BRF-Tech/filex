// Package handlers — quota_storages.go
//
// Endpoint:
//
//	GET /api/files/quota/storages   (auth)
//
// "How full is this drive", for somebody who is not an administrator.
//
// The admin panel has always had this number: `/api/admin/storages` enriches
// every row with `stats.total_size_bytes` (handlers/storages.go), which is what
// the Home page's storage card printed for an operator and for nobody else.
// The only other figure in reach was `/api/files/quota/me`, and that is a
// per-USER sum across every storage — printing it under one drive's name would
// be a number about the person wearing a label about the drive.
//
// So this answers, for the storages the caller is allowed to see and nothing
// about the ones they are not, how much of each one the caller can OPEN
// takes: the whole drive for whoever can open its root, the folders and files
// they were granted for everybody else (see StorageUsage).
package handlers

import (
	"context"
	"net/http"
	"path"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/memcache"
	"github.com/brf-tech/filex/backend/internal/model"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
)

// storageUsageTTL is how long a (files, bytes) pair is reused before it is
// recounted.
//
// The count is an aggregate over the live file rows of the storage
// (`SELECT COUNT(*), SUM(size) … WHERE storage_id=? AND type='file' AND
// deleted_at IS NULL`), or of the folders a person was granted, and Home asks
// for every visible storage on every load — so an unthrottled endpoint turns
// one page open into N aggregates, once per person, on a page people leave
// open. The figure itself moves only when the sync worker writes, and it is
// rendered as "1.2 GB" under a drive name; a few seconds of staleness is
// invisible there, while the scan is not.
//
// ⚠ Deliberately NOT shared with the admin list. That page is read by one
// operator who has just changed something and wants to see it; this one is
// read by everybody, repeatedly, and wants to be cheap.
//
// The part of a drive a person holds is counted and cached by
// acl.Resolver.OpenableUnder, for the same 15 seconds (acl openableTTL),
// because the explorer's folder rows ask it too.
const storageUsageTTL = 15 * time.Second

// storageUsage is one cached (files, bytes) pair.
type storageUsage struct {
	files int64
	bytes int64
}

// newStorageUsageCache is the process-local TTL cache of drive totals behind
// the endpoint, keyed by storage, so everybody looking at the same drive
// whole pays for one count. A memcache.Cache - filex's one in-process cache
// (internal/memcache) - with nothing behind it: the figure is recounted, not
// stored.
func newStorageUsageCache(ttl time.Duration) *memcache.Cache[int64, storageUsage] {
	return memcache.New[int64, storageUsage](memcache.Options{TTL: ttl})
}

// StorageUsageRow is one drive's answer.
type StorageUsageRow struct {
	Name string `json:"name"`
	// UsedBytes and FileCount are what the caller can open of the drive: the
	// drive's total for whoever can open its root, the sum of the folders
	// and files they were granted for anybody else.
	UsedBytes int64 `json:"used_bytes"`
	FileCount int64 `json:"file_count"`
	// Coverage is set when the figure counts only part of what it is about:
	// the drive's first scan is still running, or it is catalogued lazily
	// and not all of it (or not all of the caller's part of it) has been
	// (docs/LAZY-CATALOGUE.md). The card then draws it as a lower bound and
	// says why.
	Coverage *syncpkg.CatalogueCoverage `json:"coverage,omitempty"`
}

// AttachACL wires the RBAC resolver. nil (ACL unwired) means no grant
// filtering, matching every other file handler — but see StorageUsage: an
// unwired resolver is the single-tenant "no RBAC configured" install, where
// every enabled storage is already everybody's.
func (h *Quota) AttachACL(r *acl.Resolver) { h.ACL = r }

// StorageUsage answers per-storage usage for the signed-in caller.
//
// ⚠⚠ The filter is the SAME one the explorer's own root listing applies
// (handlers/manager.go → listVuefinder): list the enabled storages, then drop
// every one whose `acl.Set` is not `StorageVisible()`. It has to be the same
// one, because the guarantee is not "this endpoint is careful" — it is "the
// set of drives you can measure is exactly the set of drives you can open".
// Two independently-written filters would be two chances for one of them to
// answer for a drive the other hides.
//
// Two dimensions are already closed before this code runs and are named here
// so the next reader does not add a second, weaker copy of them:
//
//   - Tenancy. h.Store is the tenant-scoped store (server.go → tenantstore),
//     and ListEnabledStorages is one of the methods it confines. A tenant admin
//     never sees another provider's storages in the list at all.
//   - Root confinement. A token carrying `root:<adapter>://<rel>` (or a trusted
//     proxy's X-Filex-Root) is not looking at a storage, it is looking at one
//     folder inside one — so a whole-storage total is not its number. Rather
//     than invent a subtree total nothing else in the product reports, such a
//     caller is answered with the storage it is confined to ONLY when the
//     confinement is the storage root, and an empty list otherwise.
//
// ⚠ What this figure is: what the caller can OPEN of the drive, not the
// drive. Before 0.64 it was the drive's total for everybody who could see the
// drive, and an item-level grant did not narrow it: somebody granted one
// folder on an RBAC storage was told how full the whole storage was ("Cloud:
// 54.9 GB used" over a few folders), which is a fact about folders they were
// never shown (GitHub #149). Now:
//
//   - whoever can open the storage's root (RBAC off, an administrator, a grant
//     on the root) gets the drive's total, the figure the admin list carries,
//     cached per storage as before;
//   - everybody else gets the sum of the parts they were granted, each counted
//     once however many grants (their own, their groups') reach it: what
//     acl.Resolver.OpenableUnder answers for the storage root, the same
//     answer the explorer gives for a folder row they cannot open whole.
//
// Which parts those are is acl.Set.ReadableRoots, built from Effective and
// Grants, the rules the listing filters its rows by, never a second reading
// of the grant table here. The ancestor folders the listing shows on the way
// to a grant (CanSee) add nothing: nothing else inside them is shown. App
// locks and vaults narrow nothing either: a lock limits writing, not
// reading, and a vault is a folder its holder opens, whose bytes are theirs.
// The line that must not move is still the storage one: a drive you cannot
// open is not reported at all.
func (h *Quota) StorageUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.UserFrom(ctx)
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}

	storages, err := h.Store.ListEnabledStorages(ctx)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	// Root confinement — see the header note.
	if root, confined := confine.RootFrom(ctx); confined {
		keep := storages[:0]
		if root.Rel == "" {
			for _, s := range storages {
				if s.Name == root.Adapter {
					keep = append(keep, s)
				}
			}
		}
		storages = keep
	}

	rows := make([]StorageUsageRow, 0, len(storages))
	for _, s := range storages {
		// No resolver (no RBAC configured): every enabled storage is
		// everybody's, whole.
		var (
			set   *acl.Set
			roots []acl.Root
		)
		whole := true
		if h.ACL != nil {
			var aerr error
			set, aerr = h.ACL.LoadSet(ctx, u, s)
			if aerr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": aerr.Error()})
				return
			}
			if set != nil {
				if !set.StorageVisible() {
					continue
				}
				roots, whole = set.ReadableRoots()
			}
		}
		var (
			got storageUsage
			ok  bool
		)
		if whole {
			got, ok = h.wholeUsage(ctx, s)
		} else {
			got, ok = h.grantedUsage(ctx, set)
		}
		if !ok {
			// One unreadable drive is not a reason to refuse the others:
			// the card simply falls back to naming the kind of thing, the
			// way it did before this endpoint existed.
			continue
		}
		row := StorageUsageRow{Name: s.Name, UsedBytes: got.bytes, FileCount: got.files}
		if h.Lazy != nil {
			if whole {
				row.Coverage = h.Lazy.CatalogueCoverage(ctx, s)
			} else {
				row.Coverage = h.grantedCoverage(ctx, s, roots)
			}
		}
		rows = append(rows, row)
	}

	writeJSON(w, http.StatusOK, map[string]any{"storages": rows})
}

// wholeUsage is the drive's total (StorageStats), shared through the cache by
// everybody who can open the drive's root. ok is false when it could not be
// counted.
func (h *Quota) wholeUsage(ctx context.Context, s *model.Storage) (storageUsage, bool) {
	if got, ok := h.usage.Get(s.ID); ok {
		return got, true
	}
	files, bytes, err := h.Store.StorageStats(ctx, s.ID)
	if err != nil {
		return storageUsage{}, false
	}
	got := storageUsage{files: files, bytes: bytes}
	h.usage.Put(s.ID, got)
	return got, true
}

// grantedUsage is what set's caller can open of its storage: what
// acl.Resolver.OpenableUnder answers for the storage root, the sum of the
// parts acl.Set.ReadableRoots hands over with nothing inside anything else, so
// no file is counted twice. A grant added or taken away counts at the next
// load: the parts are the caller's grants of this request, only each part's
// figure is reused. ok is false when a part could not be counted: the sum of
// the others would be a smaller number presented as the answer.
func (h *Quota) grantedUsage(ctx context.Context, set *acl.Set) (storageUsage, bool) {
	got, err := h.ACL.OpenableUnder(ctx, set, []string{""})
	if err != nil {
		return storageUsage{}, false
	}
	part := got[""]
	return storageUsage{files: part.Files, bytes: part.Bytes}, true
}

// grantedCoverage is the drive's CatalogueCoverage for a figure about part of
// it: nil when the catalogue covers every root, though not all of the drive.
//
// A root folder is covered when the explorer would draw its size as complete
// (CatalogueSizePartial: it was listed, and nothing below it waits to be). A
// file granted alone is as complete as the folder it is in, asked the same
// way, which can call it partial while only a folder beside it waits: a lower
// bound drawn where the figure is exact says less, never something false.
// While the drive's first scan runs, or on a storage that cannot answer per
// folder, every part is as partial as the drive.
func (h *Quota) grantedCoverage(ctx context.Context, s *model.Storage, roots []acl.Root) *syncpkg.CatalogueCoverage {
	cov := h.Lazy.CatalogueCoverage(ctx, s)
	if cov == nil || cov.Reason == syncpkg.CoverageFirstScan {
		return cov
	}
	if len(roots) == 0 {
		// Nothing to open is counted in full: 0.
		return nil
	}
	dirs := make([]string, 0, len(roots))
	seen := map[string]bool{}
	for _, root := range roots {
		dir := "/" + root.Rel
		if !root.IsDir {
			dir = path.Dir(dir)
		}
		dir = db.CatalogueFolderPath(dir)
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	partial := h.Lazy.CatalogueSizePartial(ctx, s.ID, dirs)
	if partial == nil {
		return cov
	}
	for _, dir := range dirs {
		if p, asked := partial[dir]; !asked || p {
			return cov
		}
	}
	return nil
}
