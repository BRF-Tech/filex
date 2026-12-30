// Package handlers — shared.go
//
// "Shared with me": everything the caller reaches through a per-item grant
// somebody else gave them, rather than through their own role on a storage.
//
//	GET /api/files/manager/shared-with-me?limit=&offset=&sort=
//
// The data has always existed in `file_grants`, but nothing could answer this
// question: Grants.List is path-scoped ("who can see THIS folder") and
// owner-only, so a user had no way to find out what had been shared with them
// unless they were told the path. That is the one item on a Drive-style
// navigation panel with no backing endpoint (issue #14).
package handlers

import (
	"context"
	"net/http"
	"slices"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/listorder"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/thumb"
)

// Shared serves the shared-with-me listing. Mounted inside the authenticated
// /api/files group, so the session/token middleware and confine.Middleware are
// already in force.
type Shared struct {
	Store db.Store
	// ThumbSigner stamps the `thumb_url` this listing hands out. Nil emits an
	// unsigned URL, which authenticated clients still fetch fine.
	ThumbSigner *thumb.Signer
	// ThumbRefresh draws in the background what a projected row found missing
	// or stale (hydrateThumbs).
	ThumbRefresh ThumbRefresher
	// PlainMarks: as Manager.PlainMarks.
	PlainMarks PlainMarker
	// ACL carries the vault rule (acl.Resolver.VaultRoot): a row inside a
	// vault says `encrypted: "vault"`, not "folder". Nil = no vault is known.
	ACL *acl.Resolver
}

// NewShared constructs the handler.
func NewShared(store db.Store) *Shared { return &Shared{Store: store} }

// AttachThumbSigner wires the thumbnail URL stamp.
func (h *Shared) AttachThumbSigner(s *thumb.Signer) { h.ThumbSigner = s }

// AttachACL wires the resolver whose vault rule the rows' `encrypted` asks.
func (h *Shared) AttachACL(r *acl.Resolver) { h.ACL = r }

// SharedWithMe lists the items the caller holds a grant on, newest grant
// first, paginated with ?limit= (default 100, max 500) and ?offset=.
//
// Four decisions worth stating, because each of them is a place where the
// obvious implementation is wrong:
//
//  1. A grant on a FOLDER lists the folder itself, not its contents. That is
//     what the explorer needs: the row is a `dir` whose `path` is
//     adapter-qualified, so opening it navigates into the folder through the
//     ordinary listing endpoint (which applies the same grants again). Listing
//     the contents here would flatten the tree and make the row unopenable.
//
//  2. "Does not own" is expressed the way filex actually models ownership.
//     There is no per-node owner: `nodes.owner_id` exists for quota accounting
//     only and is nil for everything a sync discovered. What separates "shared
//     with me" from "mine" is where the access comes from — on an RBAC-off
//     storage every authenticated user already reaches everything by role, so
//     a grant row there is inert and the items are not "shared", they are just
//     the user's files. Hence: RBAC-enabled storages only.
//
//  3. A grant with an empty path_prefix is a whole-storage grant. It is not
//     listed as an item (its name would be empty); it is what makes the
//     storage appear in `storages` below — the "shared drive" that the panel
//     shows in its storage list rather than as a file row.
//
//  4. Tenancy is filtered explicitly, not assumed. tenantstore wraps exactly
//     three methods, and per-grant reads are not among them, so an unfiltered
//     listing here would hand a tenant the names and paths of another tenant's
//     shared folders — the same cross-tenant leak the search handler filters
//     out at handlers/search.go. Filtering only in ListEnabledStorages would
//     be filtering in a place the test harness does not even wrap.
func (h *Shared) SharedWithMe(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	limit := parseLimit(r.URL.Query().Get("limit"), 100, 500)
	offset := parseLimit(r.URL.Query().Get("offset"), 0, 1_000_000)
	// The newest grant first unless ?sort= asks otherwise (listorder; "when"
	// is `shared_at`).
	order, ok := listOrderFrom(w, r, listorder.Newest)
	if !ok {
		return
	}

	storages, err := h.Store.ListEnabledStorages(r.Context())
	if err != nil {
		writeInternal(w, r, "SharedWithMe", err)
		return
	}
	scope := scopeOf(r.Context())
	root, confined := confine.RootFrom(r.Context())

	type row struct {
		entry map[string]any
		at    int64 // grant created_at, milliseconds — the sort key
	}
	var rows []row
	sharedStorages := []string{}
	// `e2e_root` and `encrypted` on each row, as on every row outside a
	// folder listing (e2eRoots.stampRow): a file shared with the person from
	// inside an encrypted folder or a vault says so (task #189).
	roots := newE2eRoots(h.Store).withVaults(h.ACL)

	for _, st := range storages {
		// (4) tenant gate — before any read that could reveal the storage.
		if !scope.CanAccessStorage(st.ID) {
			continue
		}
		// (2) grants are only consulted on RBAC-enabled storages.
		if !st.RBACEnabled {
			continue
		}
		// Their own grants and their groups' (acl.UserGrants): shared with a
		// group they are in is shared with them.
		grants, gerr := acl.UserGrants(r.Context(), h.Store, st.ID, u)
		if gerr != nil {
			writeInternal(w, r, "SharedWithMe", gerr)
			return
		}
		// A grant naming a path inside filex's own directories is not an
		// item anybody can have been shared: a trash entry's, since a delete
		// takes the grants into the trash with the item (task #403). It
		// neither makes a row nor names the storage. ⚠ It has to be dropped
		// HERE, not left to the projector: project() builds a synthetic row
		// from the grant when the node does not project, so a filtered node
		// would come back as a bare `.filex-open` row anyway.
		grants = slices.DeleteFunc(grants, func(g *model.FileGrant) bool { return syspath.Hidden(acl.CleanRel(g.PathPrefix)) })
		if len(grants) == 0 {
			continue
		}
		// ⚠ The storage is named AFTER the root's filter, not before: a
		// caller confined to a folder (a `root:` token, X-Filex-Root) was told
		// the name of every storage it held a grant on, another storage's
		// included, while every row of those storages was held back (filex
		// #185). Confined, a storage is named only when one of the grants on
		// it survives the root - it lies inside the root, or covers it (a
		// grant on the whole storage or on a folder above the root) - which
		// can only be a grant on the root's own storage.
		named := !confined
		for i := 0; !named && i < len(grants); i++ {
			rel := acl.CleanRel(grants[i].PathPrefix)
			named = root.Within(st.Name, rel) || confine.Root{Adapter: st.Name, Rel: rel}.Within(root.Adapter, root.Rel)
		}
		if named {
			sharedStorages = append(sharedStorages, st.Name)
		}

		// One row per item: the same folder shared with the person and with
		// one of their groups is still one folder shared with them — at the
		// HIGHEST of those levels (acl.Set.Effective takes the highest too),
		// capped by the account's ceiling, as the folder itself will answer.
		best := map[string]*model.FileGrant{}
		for _, g := range grants {
			rel := acl.CleanRel(g.PathPrefix)
			if b := best[rel]; b == nil || acl.ParseLevel(g.Level) > acl.ParseLevel(b.Level) {
				best[rel] = g
			}
		}
		ceiling := acl.RoleCeiling(u.Role)
		for _, g := range grants {
			rel := acl.CleanRel(g.PathPrefix)
			if rel == "" {
				continue // (3) whole-storage grant — reported via `storages`
			}
			if best[rel] != g {
				continue
			}
			if lv := acl.ParseLevel(g.Level); lv > ceiling {
				capped := *g
				capped.Level = ceiling.String()
				g = &capped
			}
			if confined && !root.Within(st.Name, rel) {
				continue
			}
			entry := h.project(r.Context(), roots, st, g, rel)
			roots.stampRow(r.Context(), st.ID, st.Name, rel, entry)
			rows = append(rows, row{entry: entry, at: g.CreatedAt.UnixMilli()})
		}
	}

	entries := make([]map[string]any, len(rows))
	for i := range rows {
		entries[i] = rows[i].entry
	}
	listorder.SortEntries(entries, order, "shared_at")
	for i := range rows {
		rows[i].entry = entries[i]
	}

	total := len(rows)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	// A nil slice marshals to `null`, and "nothing has been shared with me" is
	// the normal state for most accounts — exactly when this list is read.
	files := make([]map[string]any, 0, end-offset)
	for _, rw := range rows[offset:end] {
		files = append(files, rw.entry)
	}
	annotateStarred(r.Context(), h.Store, files)
	annotateFolderLooks(r.Context(), h.Store, files)

	writeJSON(w, http.StatusOK, map[string]any{
		"files":     files,
		"storages":  sharedStorages,
		"total":     total,
		"limit":     limit,
		"offset":    offset,
		"truncated": end < total,
		"sort":      order.String(),
	})
}

// project turns one grant into the FileNode row the explorer renders.
//
// The indexed node is preferred — it carries size, mime, etag and a thumbnail
// — but a grant can name a path the indexer has never walked, and dropping
// those would make "shared with me" quietly incomplete for exactly the folder
// somebody just shared. So an un-indexed grant becomes a synthetic row built
// from the grant itself: enough to render and to navigate into.
// hydrateOwnerName is Manager.hydrateOwnerNames for a single row.
func (h *Shared) hydrateOwnerName(ctx context.Context, n *model.Node) {
	ids := make([]int64, 0, 2)
	if n.OwnerID != nil && *n.OwnerID > 0 {
		ids = append(ids, *n.OwnerID)
	}
	if n.LastActorID != nil && *n.LastActorID > 0 && (n.OwnerID == nil || *n.LastActorID != *n.OwnerID) {
		ids = append(ids, *n.LastActorID)
	}
	if len(ids) == 0 {
		return
	}
	names, err := h.Store.GetUserDisplayNames(ctx, ids)
	if err != nil {
		return
	}
	if n.OwnerID != nil {
		n.OwnerName = names[*n.OwnerID]
	}
	if n.LastActorID != nil {
		n.LastActorName = names[*n.LastActorID]
	}
}

func (h *Shared) project(ctx context.Context, roots *e2eRoots, st *model.Storage, g *model.FileGrant, rel string) map[string]any {
	var entry map[string]any
	hash := pathkey.Hash(st.ID, normalizeDBPath(rel))
	if node, err := h.Store.GetNodeByPath(ctx, st.ID, hash); err == nil && node != nil {
		hydrateThumbs(ctx, h.Store, h.ThumbRefresh, []*model.Node{node})
		hydrateLinkStates(ctx, h.Store, []*model.Node{node})
		// set=nil: the caller's visibility is already decided — they hold the
		// grant. Passing an acl.Set here would re-derive the same answer and
		// stamp `perm` from it; the grant's own level is the more precise
		// value and is written below.
		// No batch to build here — one node, so the owner lookup is one query
		// with one id in it, and only when the row actually has an owner.
		var viewer int64
		if u := auth.UserFrom(ctx); u != nil {
			viewer = u.ID
		}
		h.hydrateOwnerName(ctx, node)
		if projected := projectFileNodes(st.Name, []*model.Node{node}, false, nil, h.ThumbSigner, viewer); len(projected) == 1 {
			entry = projected[0]
			stampPlaintext(projected, roots.plaintextAmong(ctx, h.PlainMarks, []*model.Node{node}))
		}
	}
	if entry == nil {
		typ := "file"
		if g.IsDir {
			typ = "dir"
		}
		entry = map[string]any{
			"path":     joinAdapterPath(st.Name, rel),
			"basename": baseName(rel),
			"type":     typ,
			"size":     int64(0),
			"storage":  st.Name,
		}
	}
	entry["perm"] = acl.ParseLevel(g.Level).String()
	entry["shared"] = true
	entry["shared_at"] = g.CreatedAt.UnixMilli()
	return entry
}

// attachStorageNames moved to meta.go as (*Meta).rows — the starred / recent /
// tag listings now stamp `perm` and `read_only` beside the storage name, and
// that needs the ACL resolver the Meta handler carries.
