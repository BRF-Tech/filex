// Package handlers — meta.go
//
// Starred / Recently-opened endpoints, and the row shape the tag listings
// share with them. All require an authenticated user; starred and recent are
// PER-USER (stored on user_node_meta). Tags — personal and team since v0.43.0
// — have their own file, tags.go.
//
//	POST /api/files/manager/star        body {node_id, starred: bool}
//	GET  /api/files/manager/star/list?storage_id=…&limit=&offset=&sort=
//	POST /api/files/manager/recent      body {node_id}
//	GET  /api/files/manager/recent?limit=&offset=&sort=
package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/listorder"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nodefilter"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/thumb"
)

const (
	userMetaKeyStarred = "starred"
	userMetaKeyOpened  = "last_opened"
)

// Meta hosts the tags / star / recent endpoints.
type Meta struct {
	Store db.Store
	// FileLocks: as Manager.FileLocks.
	FileLocks *filelock.Service
	// ACL is the RBAC resolver the folder listing consults for its per-row
	// `perm`. Optional — nil means no enforcement and no `perm` on the wire,
	// exactly as the folder listing behaves with the resolver unwired.
	ACL *acl.Resolver
	// ThumbSigner stamps the `thumb_url` these rows hand out, as the folder
	// listing's does (thumb_url.go). Nil emits it unsigned.
	ThumbSigner *thumb.Signer
	// ThumbRefresh draws in the background what these rows found missing or
	// stale (hydrateThumbs).
	ThumbRefresh ThumbRefresher
	// PlainMarks: as Manager.PlainMarks.
	PlainMarks PlainMarker
	// AI suggests tags (tags_suggest.go). Nil or switched off: the route
	// refuses.
	AI *aisearch.Service
}

// NewMeta constructs the handler.
func NewMeta(store db.Store) *Meta { return &Meta{Store: store} }

// AttachACL wires the RBAC/ACL resolver so every starred / recent / tag row
// carries the caller's effective level on it.
func (h *Meta) AttachACL(r *acl.Resolver) { h.ACL = r }

// AttachThumbSigner wires the thumbnail URL stamp.
func (h *Meta) AttachThumbSigner(s *thumb.Signer) { h.ThumbSigner = s }

// metaRow is a node row as the starred / recent / tag listings put it on the
// wire: the indexed node, plus the two facts the explorer's context menu
// needs to decide which verbs a row gets.
//
// ⚠⚠ THE CONTEXT MENU MUST BE THE SAME EVERYWHERE (owner, 2026-09-19: "son
// kullanılanlar, ana sayfa gibi sayfalarda context menu eksik kalıyor").
// A folder listing stamps `perm` on each entry (manager.go, projectFileNodes)
// and `read_only` on the response, and the explorer gates Rename / Delete /
// Move / Share on those two. These three listings emitted neither, so a row on
// Recent, Starred, a tag view or the Home cards had no level of its own and
// fell back to the level of the folder last opened — which on the landing
// page is no folder at all — and the menu came up with every write verb
// missing (or, after a writable folder had been visited, with all of them,
// on a read-only mount). The row has to say for itself what may be done to
// it, because in these views there is no folder to ask.
type metaRow struct {
	*model.Node
	// ShownSize is the row's `size`, left out when the caller may not be
	// told it (shownSize, openable_sizes.go).
	ShownSize shownSize `json:"size,omitzero"`
	// Perm is the caller's effective level on this node (`set.Effective`),
	// omitted when the ACL resolver is unwired — the same contract as the
	// folder listing's per-entry `perm`.
	Perm string `json:"perm,omitempty"`
	// ReadOnly is the holding storage's read-only flag. Never omitted: a
	// consumer must be able to tell "writable" from "an older server that
	// did not say".
	ReadOnly bool `json:"read_only"`
	// Locked/Lock: an app plugin holds this file read-only (see
	// app_plugins_badges.go); AppState: the `<plugin>:<key>` state keys apps
	// keep on it.
	Locked   bool           `json:"locked,omitempty"`
	Lock     map[string]any `json:"lock,omitempty"`
	AppState []string       `json:"app_state,omitempty"`
	// Editing: somebody has the file open for editing (file_locks.go), as on
	// a folder listing.
	Editing map[string]any `json:"editing,omitempty"`
	// Look is how the folder is drawn for the caller (GitHub #157), as on
	// the folder listing's rows (annotateFolderLooks).
	Look *model.FolderLook `json:"look,omitempty"`
	// ThumbURL is present exactly when the thumbnail endpoint would serve an
	// image for this file (thumbServable) — the folder listing's rule. The
	// client used to build `/api/files/thumb/<id>` for EVERY file on these
	// rows and got `404 "not ready"` for each one it could not have.
	ThumbURL string `json:"thumb_url,omitempty"`
	// ThumbNote says why a file has no thumbnail when the reason is the
	// file's: corrupt, encrypted or too_large (thumb.NoteOf, the folder
	// listing's rule). Absent otherwise.
	ThumbNote string `json:"thumb_note,omitempty"`
	// E2eRoot is the end-to-end encrypted folder the node sits in, as a wire
	// path — absent for every other node. The client needs it to name a row
	// whose name is encrypted (see e2eRoots).
	E2eRoot string `json:"e2e_root,omitempty"`
	// Encrypted is how a FILE row is end-to-end encrypted, "folder", "vault"
	// or "file" (a `.fxe`; encryptedKind, the folder listing's rule; task
	// #189) - absent for a folder and for a plain file. An app's interface
	// opened from Recent, Starred or a tag view is told it as is.
	Encrypted string `json:"encrypted,omitempty"`
	// Plaintext: the file lies in an encrypted folder and is not encrypted
	// (plaintextAmong).
	Plaintext bool `json:"plaintext,omitempty"`
	// Kind is what the row is (nodefilter.KindOf), as on a folder listing.
	Kind string `json:"kind,omitempty"`
	// Starred: the caller starred this node (one query per response,
	// starredAmong). Omitted otherwise.
	Starred bool `json:"starred,omitempty"`
	// StarredAt / OpenedAt: when the caller starred / last opened it, in
	// milliseconds - the order the Starred and Recent views are in. Before
	// 0.54 neither was on the wire, and the explorer drew "Recent" in the
	// file's modification order (audit D3).
	StarredAt int64 `json:"starred_at,omitempty"`
	OpenedAt  int64 `json:"opened_at,omitempty"`
}

// rows turns the store's node rows into the wire shape: storage NAME,
// `perm` and `read_only` on every row. Always a non-nil slice.
//
// The storage name is what a qualified path needs — a node row carries only a
// numeric `storage_id`, and a client in multi-storage mode cannot build the
// `name://path` it needs to open a row from a number, so before the name was
// attached these lists rendered names the user could click and nothing
// happened. One storage query per call, one ACL set per storage per call.
//
// ⚠⚠ A row is only as good as the id it was asked by, and these lists are
// keyed on ids recorded earlier: a star was once accepted on any id
// (GHSA-8j7x-6r68-rqg5), and what was planted then is still in the database.
// So a node the caller may not see now makes no row (shownTo), and nothing
// made from a file's content is put on one they may not open.
func (h *Meta) rows(ctx context.Context, nodes []*model.Node) []metaRow {
	nodes, sets := h.shownTo(ctx, nodes)
	out := make([]metaRow, 0, len(nodes))
	if len(nodes) == 0 {
		return out
	}
	byID := map[int64]*model.Storage{}
	if storages, err := h.Store.ListEnabledStorages(ctx); err == nil {
		for _, st := range storages {
			byID[st.ID] = st
		}
	}
	roots := newE2eRoots(h.Store).withVaults(h.ACL)
	hydrateThumbs(ctx, h.Store, h.ThumbRefresh, nodes)
	// A link row says why it will not open (`link_state` on the node, read
	// by packages/core lib/nodeRow), as the folder listing does.
	hydrateLinkStates(ctx, h.Store, nodes)
	plain := roots.plaintextAmong(ctx, h.PlainMarks, nodes)
	for _, n := range nodes {
		if n == nil {
			continue
		}
		// An encrypted folder's key file is bookkeeping, hidden from every
		// listing (syspath.Unlisted); it is not "recent", "starred" or tagged
		// either.
		if syspath.Unlisted(n.Name) {
			continue
		}
		// ⚠ Recent, Starred and every tag view come through here, and each
		// is keyed on a node id recorded while the node was in front of
		// somebody. Anyone who reached `.filex-open/` before it was hidden —
		// a notification click did exactly that (2026-09-21) — and opened
		// the working copy there has it in Recent, its Location column naming
		// the internal folder; a starred or tagged file later moved into one
		// would follow it the same way. syspath.Hidden is the rule every
		// listing applies; this is the listing for these three views.
		if syspath.Hidden(n.Path) {
			continue
		}
		row := metaRow{Node: n, ShownSize: shownSize{n}, Kind: nodefilter.KindOf(n.Name, n.Mime, n.Type == model.NodeTypeDirectory)}
		// ⚠ Only for who may open the file: a thumbnail is drawn from its
		// content, and the URL is signed, so whoever holds it is served
		// without being asked again (thumbURL).
		if n.Type == model.NodeTypeFile && mayRead(h.ACL, sets[n.StorageID], n.Path) {
			if thumbServable(n.Thumb) {
				row.ThumbURL = thumbURL(h.ThumbSigner, n.ID, n.StorageID, n.Thumb)
			} else {
				row.ThumbNote = thumb.NoteOf(n.Thumb)
			}
		}
		// ⚠ These rows are the node serialized as it is: the thumbnail row
		// (its cache path, a generator's error text) is the server's
		// business, and `thumb_url` and `thumb_note` above are all a client
		// is owed.
		n.Thumb = nil
		st := byID[n.StorageID]
		if st != nil {
			n.Storage = st.Name
			row.ReadOnly = st.ReadOnly
			row.E2eRoot = roots.of(ctx, n.StorageID, st.Name, n.Path)
			row.Encrypted = roots.encryptedOf(ctx, n.StorageID, n.Path, n.Type != model.NodeTypeDirectory)
			row.Plaintext = plain[n.ID]
			if h.ACL != nil {
				row.Perm = permString(sets[n.StorageID], n.Path)
			}
		}
		out = append(out, row)
	}
	// A row the caller cannot open whole (a folder on the way to a grant)
	// says the size and date of what they can open below it, not its own
	// (openable_sizes.go, GitHub #149).
	shown := make([]*model.Node, len(out))
	for i := range out {
		shown[i] = out[i].Node
	}
	scopeNodes(ctx, h.ACL, func(id int64) *acl.Set { return sets[id] }, shown)
	// App badges, one storage at a time.
	byStorage := map[int64][]int{}
	for i, row := range out {
		byStorage[row.StorageID] = append(byStorage[row.StorageID], i)
	}
	for sid, idx := range byStorage {
		rels := make([]string, len(idx))
		for j, i := range idx {
			rels[j] = strings.Trim(out[i].Path, "/")
		}
		editing := editingOf(ctx, h.FileLocks, sid, rels, h.ACL, sets[sid])
		for j, i := range idx {
			out[i].Editing = editing[rels[j]]
		}
		badges := appBadgesFor(ctx, h.Store, sid, rels)
		for j, i := range idx {
			b, ok := badges[rels[j]]
			if !ok || !mayRead(h.ACL, sets[sid], rels[j]) {
				continue
			}
			if b.Lock != nil {
				out[i].Locked = true
				out[i].Lock = lockView(b.Lock)
				if out[i].Perm == "editor" || out[i].Perm == "owner" {
					out[i].Perm = "viewer"
				}
			}
			out[i].AppState = b.State
		}
	}
	ids := make([]int64, len(out))
	for i := range out {
		ids[i] = out[i].ID
	}
	starred := starredAmong(ctx, h.Store, ids)
	for i := range out {
		out[i].Starred = starred[out[i].ID]
	}
	dirs := make([]int64, 0, len(out))
	for i := range out {
		if out[i].Type == model.NodeTypeDirectory {
			dirs = append(dirs, out[i].ID)
		}
	}
	if looks := folderLooksFor(ctx, h.Store, dirs); len(looks) > 0 {
		for i := range out {
			if l, ok := looks[out[i].ID]; ok && out[i].Type == model.NodeTypeDirectory {
				out[i].Look = &l
			}
		}
	}
	return out
}

// shownTo keeps the nodes a row may be made of: the ones the explorer would
// list for the caller (acl.Set.CanSee) - what they may open, and the folders
// on the way to it (GitHub #149). It answers the ACL set of each storage as
// well. A storage that is switched off, or whose set cannot be read, shows
// nothing. Without a resolver (tests) every node stays.
func (h *Meta) shownTo(ctx context.Context, in []*model.Node) ([]*model.Node, map[int64]*acl.Set) {
	sets := map[int64]*acl.Set{}
	if h.ACL == nil || len(in) == 0 {
		return in, sets
	}
	storages, err := h.Store.ListEnabledStorages(ctx)
	if err != nil {
		return nil, sets
	}
	byID := make(map[int64]*model.Storage, len(storages))
	for _, st := range storages {
		byID[st.ID] = st
	}
	user := auth.UserFrom(ctx)
	out := make([]*model.Node, 0, len(in))
	for _, n := range in {
		if n == nil {
			continue
		}
		set, known := sets[n.StorageID]
		if !known {
			if st := byID[n.StorageID]; st != nil {
				if s, err := h.ACL.LoadSet(ctx, user, st); err == nil {
					set = s
				}
			}
			sets[n.StorageID] = set
		}
		if set.CanSee(n.Path) {
			out = append(out, n)
		}
	}
	return out, sets
}

// userMetaList answers one page of a per-person view (Starred, Recent): the
// rows in the asked order (newest first by default), each stamped with the
// person's own time by stamp, and `total` / `offset` / `truncated` so the
// explorer can say the list goes on and load the rest (audit D3). A
// storage_id narrows the page to one storage. A row the caller may not see
// any more is left out of its page (rows), so a page can be shorter than
// `limit`: the next one starts at offset + limit, not at the rows received.
func (h *Meta) userMetaList(w http.ResponseWriter, r *http.Request, userID int64, key string, defLimit, maxLimit int, stamp func(*metaRow, time.Time)) {
	q := r.URL.Query()
	limit := parseLimit(q.Get("limit"), defLimit, maxLimit)
	offset := parseLimit(q.Get("offset"), 0, 1_000_000)
	order, ok := listOrderFrom(w, r, listorder.Newest)
	if !ok {
		return
	}
	if h.ACL != nil && (order.Key == listorder.KeySize || order.Key == listorder.KeyModified) {
		h.userMetaListScoped(w, r, userID, key, order, limit, offset, stamp)
		return
	}
	entries, total, err := h.Store.UserNodeMetaPage(r.Context(), userID, key, order, limit, offset)
	if err != nil {
		writeInternal(w, r, "userMetaList", err)
		return
	}
	at := make(map[int64]time.Time, len(entries))
	nodes := make([]*model.Node, 0, len(entries))
	for _, e := range entries {
		n, gerr := h.Store.GetNode(r.Context(), e.NodeID)
		if gerr != nil || n == nil || n.DeletedAt != nil {
			continue
		}
		at[n.ID] = e.At
		nodes = append(nodes, n)
	}
	nodes = confineNodesToTenant(r.Context(), nodes)
	nodes = confineNodesToRoot(r.Context(), h.Store, nodes)
	if v := q.Get("storage_id"); v != "" {
		if storageID, perr := strconv.ParseInt(v, 10, 64); perr == nil && storageID > 0 {
			nodes = filterByStorage(nodes, storageID)
		}
	}
	rows := h.rows(r.Context(), nodes)
	for i := range rows {
		if t, ok := at[rows[i].ID]; ok && !t.IsZero() {
			stamp(&rows[i], t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":     rows,
		"limit":     limit,
		"offset":    offset,
		"total":     total,
		"truncated": offset+len(entries) < total,
		"sort":      order.String(),
	})
}

// userMetaListScoped is userMetaList sorted by size or date where a row may
// not show its recorded figures (GitHub #149). The database orders by the
// recorded ones, so a folder on the way to a grant took the place its hidden
// size or date gave it even though the row printed the person's own part: the order told what the
// figure no longer did. Here the list is read whole (up to
// db.UserMetaNodesMax, the newest flagged first), given the figures its rows
// show, sorted by those and then cut into the page. `total` is the rows the
// person is shown, after the tenant, root, permission and storage narrowing.
func (h *Meta) userMetaListScoped(w http.ResponseWriter, r *http.Request, userID int64, key string, order listorder.Order, limit, offset int, stamp func(*metaRow, time.Time)) {
	ctx := r.Context()
	nodes, err := h.Store.ListNodesByUserMeta(ctx, userID, key, db.UserMetaNodesMax)
	if err != nil {
		writeInternal(w, r, "userMetaListScoped", err)
		return
	}
	nodes = confineNodesToTenant(ctx, nodes)
	nodes = confineNodesToRoot(ctx, h.Store, nodes)
	if v := r.URL.Query().Get("storage_id"); v != "" {
		if storageID, perr := strconv.ParseInt(v, 10, 64); perr == nil && storageID > 0 {
			nodes = filterByStorage(nodes, storageID)
		}
	}
	nodes, sets := h.shownTo(ctx, nodes)
	// The size and date each row is owed (openable_sizes.go) before the list
	// is sorted by them; rows does it again for the page it serializes, from
	// the same cached figures.
	scopeNodes(ctx, h.ACL, func(id int64) *acl.Set { return sets[id] }, nodes)
	listorder.SortNodes(nodes, order)
	total := len(nodes)
	start := min(offset, total)
	page := nodes[start:min(start+limit, total)]
	ids := make([]int64, len(page))
	for i, n := range page {
		ids[i] = n.ID
	}
	at, err := h.Store.UserNodeMetaAt(ctx, userID, key, ids)
	if err != nil {
		writeInternal(w, r, "userMetaListScoped", err)
		return
	}
	rows := h.rows(ctx, page)
	for i := range rows {
		if t, ok := at[rows[i].ID]; ok && !t.IsZero() {
			stamp(&rows[i], t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":     rows,
		"limit":     limit,
		"offset":    offset,
		"total":     total,
		"truncated": start+len(page) < total,
		"sort":      order.String(),
	})
}

// Tags live in tags.go (personal + team, v0.43.0).

// ─────────────────── Starred ───────────────────

type starReq struct {
	NodeID  int64 `json:"node_id"`
	Starred bool  `json:"starred"`
}

// SetStar toggles the starred flag for the current user on a node.
func (h *Meta) SetStar(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	var req starReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.NodeID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad node_id"})
		return
	}
	// ⚠⚠ The write is what makes this a leak, which is why the check is HERE
	// and not only on the listing below.
	//
	// "user_node_meta rows are keyed by user_id, so a user only ever reads
	// their own" is true of the SQL and false of the system: the caller
	// chooses which node id enters their own keyset. Star an arbitrary id,
	// list it back, read the joined node row's path/name/size/storage, unstar.
	// That turns a bookmark into a universal node-id oracle — the
	// reconnaissance step that aims every other id-addressed endpoint. The
	// listing is filtered too (defence in depth, and it covers rows planted
	// before this landed), but only the write closes the oracle.
	//
	// ⚠⚠ Tenant and token root are two of the three questions; the account's
	// own access is the third (GHSA-8j7x-6r68-rqg5). tagNode asks all of them
	// and gives one 404 for a node outside any of them and for an id that is
	// nothing.
	if req.Starred {
		if _, _, ok := h.tagNode(w, r, req.NodeID); !ok {
			return
		}
	} else if !h.mayUnstar(w, r, u.ID, req.NodeID) {
		return
	}
	var err error
	if req.Starred {
		err = h.Store.SetUserNodeMeta(r.Context(), u.ID, req.NodeID, userMetaKeyStarred, "1")
	} else {
		err = h.Store.DeleteUserNodeMeta(r.Context(), u.ID, req.NodeID, userMetaKeyStarred)
	}
	if err != nil {
		writeInternal(w, r, "SetStar", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"starred": req.Starred,
		"node_id": req.NodeID,
	})
}

// mayUnstar: a star may be taken off whatever happened to the caller's access
// since, inside their tenant and the token's root. ⚠ Only a star that is
// there: for a node they may not see and never starred the answer is the 404
// of an id that is nothing, so removing one does not tell which ids exist.
func (h *Meta) mayUnstar(w http.ResponseWriter, r *http.Request, userID, nodeID int64) bool {
	at, err := h.Store.UserNodeMetaAt(r.Context(), userID, userMetaKeyStarred, []int64{nodeID})
	if err != nil {
		writeInternal(w, r, "SetStar", err)
		return false
	}
	if _, starred := at[nodeID]; starred {
		return ownsNode(w, r, h.Store, nodeID, "node") && rootNodeAllowed(w, r, h.Store, nodeID)
	}
	_, _, ok := h.tagNode(w, r, nodeID)
	return ok
}

// ListStarred returns one page of the user's starred nodes, newest star
// first unless ?sort= asks otherwise, each with `starred_at`.
func (h *Meta) ListStarred(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	h.userMetaList(w, r, u.ID, userMetaKeyStarred, 50, 500, func(row *metaRow, t time.Time) {
		row.StarredAt = t.UnixMilli()
	})
}

// ─────────────────── Recently opened ───────────────────

type recentReq struct {
	NodeID int64 `json:"node_id"`
}

// SetRecent records that the current user opened a node.
func (h *Meta) SetRecent(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	var req recentReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.NodeID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad node_id"})
		return
	}
	// Same oracle as SetStar, same reasoning — see the note there.
	if _, _, ok := h.tagNode(w, r, req.NodeID); !ok {
		return
	}
	ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	if err := h.Store.SetUserNodeMeta(r.Context(), u.ID, req.NodeID, userMetaKeyOpened, ts); err != nil {
		writeInternal(w, r, "SetRecent", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ListRecent returns one page of the nodes the current user opened, the
// latest opening first unless ?sort= asks otherwise, each with `opened_at`.
func (h *Meta) ListRecent(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	h.userMetaList(w, r, u.ID, userMetaKeyOpened, 20, 200, func(row *metaRow, t time.Time) {
		row.OpenedAt = t.UnixMilli()
	})
}

// parseLimit defaults / clamps a string query param.
func parseLimit(s string, def, max int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// filterByStorage narrows the slice to nodes in a particular storage.
func filterByStorage(in []*model.Node, storageID int64) []*model.Node {
	out := in[:0]
	for _, n := range in {
		if n.StorageID == storageID {
			out = append(out, n)
		}
	}
	return out
}

// confineNodesToTenant drops nodes whose storage the request's tenant cannot
// reach. Unscoped (single-tenant mode) and supertenant callers get the slice
// back untouched, so this is inert on the installs that are not multi-tenant.
//
// Deliberately a post-filter rather than a WHERE clause: these listings come
// from three different store queries, none of which takes a storage set, and a
// filter applied once at the handler cannot be forgotten by one of them. ⚠ The
// cost is that `limit` is spent before the filter runs, so a tenant on a busy
// instance can get fewer rows than it asked for — the same known trade-off
// handlers/search.go makes.
func confineNodesToTenant(ctx context.Context, in []*model.Node) []*model.Node {
	scope, confined := confinedScope(ctx)
	if !confined {
		return in
	}
	out := in[:0]
	for _, n := range in {
		if n != nil && scope.CanAccessStorage(n.StorageID) {
			out = append(out, n)
		}
	}
	return out
}
