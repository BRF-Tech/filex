package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nodefilter"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// Search handles /api/files/search.
type Search struct {
	Index *search.Index
	Store db.Store
	ACL   *acl.Resolver
	// AI answers `scope=meaning` (search_meaning.go). Nil or switched off:
	// that scope is refused, and nothing else changes.
	AI *aisearch.Service
	// PlainMarks: as Manager.PlainMarks.
	PlainMarks PlainMarker
}

// NewSearch constructs a Search handler.
func NewSearch(idx *search.Index, store db.Store) *Search {
	return &Search{Index: idx, Store: store}
}

// AttachACL wires the RBAC resolver so search results are filtered to the
// paths the caller may see (prevents cross-user enumeration via search).
func (h *Search) AttachACL(r *acl.Resolver) { h.ACL = r }

// tagFilterMax caps how many nodes ONE tag contributes to a filter.
//
// The filter is applied inside the index as a document-ID set, which is
// exact and lets `limit` count filtered results — but the set has to be
// materialised first. 10k nodes per tag is far past any hand-applied
// tag and keeps a runaway tag from turning one search into a
// ten-thousand-clause boolean query. A tag larger than this is truncated
// newest-first (the order ListNodesByTagIDs returns), which is stated in
// docs/SEARCH.md rather than silently absorbed.
const tagFilterMax = 10000

// resolveTagFilter turns the parsed `tag:` / `-tag:` tokens into the
// node-ID sets the index filters on, plus the include-set nodes
// themselves (so a bare `tag:x` needs no second round trip).
//
// Several tags AND: a filter narrows. A tag nobody has ever applied
// resolves to an empty include set, and an empty include set with
// Restrict set means "no results" — never "ignore the filter", which
// would answer a typo'd tag with the entire storage.
//
// v0.43.0: a `tag:x` means every tag named x (by tagname.Key) that the
// CALLER can see — their personal x and their tenant's team x — and nobody
// else's. Before, it read the one shared label, so `tag:` was a way to list
// files by a label somebody else had put on them; now a personal tag filters
// only its owner's searches. No caller in the context (never on these
// authenticated routes) resolves every tag to nothing: fail closed.
func resolveTagFilter(ctx context.Context, store db.Store, p search.Parsed) (*search.Filter, []*model.Node, error) {
	if !p.HasTagFilter() {
		return nil, nil, nil
	}
	caller, known := tagCallerOf(ctx)
	nodesTagged := func(tag string) ([]*model.Node, error) {
		if !known {
			return nil, nil
		}
		ids, _, err := resolveTagIDs(ctx, store, caller, tag, "")
		if err != nil || len(ids) == 0 {
			return nil, err
		}
		return store.ListNodesByTagIDs(ctx, ids, tagFilterMax)
	}
	f := &search.Filter{}
	var included []*model.Node
	for i, tag := range p.Tags {
		nodes, err := nodesTagged(tag)
		if err != nil {
			return nil, nil, err
		}
		if i == 0 {
			f.Restrict = true
			included = nodes
			continue
		}
		keep := map[int64]bool{}
		for _, n := range nodes {
			keep[n.ID] = true
		}
		narrowed := included[:0]
		for _, n := range included {
			if keep[n.ID] {
				narrowed = append(narrowed, n)
			}
		}
		included = narrowed
	}
	for _, n := range included {
		f.IncludeIDs = append(f.IncludeIDs, n.ID)
	}
	for _, tag := range p.ExcludeTags {
		nodes, err := nodesTagged(tag)
		if err != nil {
			return nil, nil, err
		}
		for _, n := range nodes {
			f.ExcludeIDs = append(f.ExcludeIDs, n.ID)
		}
	}
	return f, included, nil
}

// tagFilterAccepts applies a resolved filter to one node ID — the SQL
// LIKE path, where there is no index to push the filter into.
func tagFilterAccepts(f *search.Filter, id int64) bool {
	if f == nil {
		return true
	}
	for _, ex := range f.ExcludeIDs {
		if ex == id {
			return false
		}
	}
	if !f.Restrict {
		return true
	}
	for _, in := range f.IncludeIDs {
		if in == id {
			return true
		}
	}
	return false
}

// sortByRank puts fallback rows in the same tier order the index path
// uses. Without it an index-less install would answer the same query in
// a different order — `ORDER BY name` — and "exact matches rank first"
// would be true on one deployment and false on the next.
//
// The plan carries the prepared query, so the subsequence scorer runs
// once per row rather than once per comparison, and the shorter path
// wins a tie exactly as it does on the index path.
func sortByRank(results []searchResult, plan search.Fallback) {
	sort.SliceStable(results, func(a, b int) bool {
		ra := plan.Rank(results[a].Name, results[a].Path)
		rb := plan.Rank(results[b].Name, results[b].Path)
		if ra != rb {
			return ra < rb
		}
		if len(results[a].Path) != len(results[b].Path) {
			return len(results[a].Path) < len(results[b].Path)
		}
		return results[a].Name < results[b].Name
	})
}

type searchRequest struct {
	StorageID int64  `json:"storage_id"`
	Query     string `json:"query"`
	Limit     int    `json:"limit"`
	// Scope selects the fields consulted: "name" | "content" | "all"
	// (default all — name hits ranked first, so pre-v0.2 clients see the
	// same ordering they always did, plus content hits after).
	Scope string `json:"scope"`
}

// searchResult is one hit in the response: the node row plus the v0.2
// content-search additions. Embedding keeps the wire shape backward
// compatible — old clients simply ignore snippet/matched.
type searchResult struct {
	*model.Node
	// ShownSize is the row's `size`, left out when the caller may not be
	// told it (shownSize, openable_sizes.go).
	ShownSize shownSize `json:"size,omitzero"`
	// Snippet is a short plain-text fragment around a content match with
	// the matched terms wrapped in « » ("" for name-only hits, never HTML).
	Snippet string `json:"snippet"`
	// Matched reports which side(s) hit: "name" | "content" | "both" | "meaning"
	// (the AI search, ScopeMeaning).
	Matched string `json:"matched"`
	// OwnerSelf says the CALLER owns this row.
	//
	// It lives on the wrapper rather than on model.Node because it is not a
	// property of the file: it is the answer to "is this mine", which depends
	// on who asked. The listing projection already answers it the same way
	// (handlers/manager.go, `owner_self`), and it has to be answered HERE for
	// the same reason it is answered there — the embeddable client is mounted
	// in hosts that have no idea which filex account the session belongs to,
	// so a raw `owner_id` it cannot compare against anything is a number, not
	// an owner. Omitted when false, exactly like the listing's key.
	OwnerSelf bool `json:"owner_self,omitempty"`
	// E2eRoot is the end-to-end encrypted folder the hit sits in (a wire
	// path); absent otherwise. See e2eRoots.
	E2eRoot string `json:"e2e_root,omitempty"`
	// Encrypted is how a FILE hit is end-to-end encrypted, "folder", "vault"
	// or "file" (a `.fxe`; encryptedKind, the folder listing's rule; task
	// #189); absent otherwise. An app's interface opened from a search
	// result is told it.
	Encrypted string `json:"encrypted,omitempty"`
	// Plaintext: the file lies in an encrypted folder and is not encrypted
	// (plaintextAmong).
	Plaintext bool `json:"plaintext,omitempty"`
	// Score is the ranker's number for this hit, bigger is better within a
	// tier (filex 0.54, audit D7: the admin search test printed 0.000 for
	// every row because the client made it up).
	Score float64 `json:"score"`
	// Starred: the caller starred this row (omitted otherwise). One query
	// per response (starredAmong), so the explorer needs no star list.
	Starred bool `json:"starred,omitempty"`
	// Kind is what the row is (nodefilter.KindOf), the word the type
	// narrowing and the explorer's Type chip use.
	Kind string `json:"kind,omitempty"`
}

// describeHits fills in the two things a raw node row cannot say about
// itself, for the rows this response is about to return.
//
//  1. WHICH DRIVE it came from. `model.Node.Storage` exists precisely for the
//     handlers that return nodes outside a folder listing, and search was the
//     one left out: a hit carried a numeric `storage_id` and no name, so a
//     client in multi-storage mode could not build the `name://path` it needs
//     to open one. That is the same defect that made the recently-opened tray
//     list files which did nothing when clicked (see the field's own comment).
//  2. WHO OWNS IT, by name, and whether that is the caller. `owner_id` was
//     already on the wire (migrations 00004 + 00038 put it on the row); the
//     display name and `owner_self` were not, which left every consumer with
//     a number it could neither show nor compare.
//
// Both lookups are batched/cached per response: one GetStorage per distinct
// storage, one GetUserDisplayNames for every owner and last-actor at once.
func (h *Search) describeHits(ctx context.Context, rows []searchResult) {
	if len(rows) == 0 {
		return
	}
	var viewer int64
	if u := auth.UserFrom(ctx); u != nil {
		viewer = u.ID
	}

	storages := map[int64]string{}
	seen := map[int64]bool{}
	ids := make([]int64, 0, 8)
	for _, res := range rows {
		if res.Node == nil {
			continue
		}
		if _, ok := storages[res.StorageID]; !ok {
			name := ""
			if st, err := h.Store.GetStorage(ctx, res.StorageID); err == nil && st != nil {
				name = st.Name
			}
			storages[res.StorageID] = name
		}
		for _, id := range []*int64{res.OwnerID, res.LastActorID} {
			if id == nil || *id <= 0 || seen[*id] {
				continue
			}
			seen[*id] = true
			ids = append(ids, *id)
		}
	}

	names := map[int64]string{}
	if len(ids) > 0 {
		// A failed lookup costs the names, not the rows: a hit with an
		// owner_id and no owner_name is what the wire already means by "the
		// server could not resolve it", and dropping the whole response over
		// a display name would be the wrong trade.
		if resolved, err := h.Store.GetUserDisplayNames(ctx, ids); err == nil {
			names = resolved
		}
	}

	for i := range rows {
		n := rows[i].Node
		if n == nil {
			continue
		}
		if n.Storage == "" {
			n.Storage = storages[n.StorageID]
		}
		if n.OwnerID != nil {
			n.OwnerName = names[*n.OwnerID]
			rows[i].OwnerSelf = viewer > 0 && *n.OwnerID == viewer
		}
		if n.LastActorID != nil {
			n.LastActorName = names[*n.LastActorID]
		}
	}
}

// Search returns up to N matching nodes.
//
// Strategy: try Bleve first; on miss/empty, fall back to SQL LIKE on the
// `nodes.name` column.
//
// Accepts both POST {query, storage_id, limit} (canonical) and
// GET ?q=…&storage_id=…&limit=… (admin SPA's toolbar search). The GET
// form lets the SFC degrade gracefully when the embedder hasn't wired
// the POST flow.
func (h *Search) Search(w http.ResponseWriter, r *http.Request) {
	var req searchRequest
	var filterValues nodefilter.Values = url.Values{}
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		filterValues = q
		req.Query = q.Get("q")
		if req.Query == "" {
			req.Query = q.Get("query")
		}
		if v := q.Get("storage_id"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				req.StorageID = n
			}
		}
		if v := q.Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				req.Limit = n
			}
		}
		req.Scope = q.Get("scope")
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil || json.Unmarshal(body, &req) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
			return
		}
		var fields map[string]any
		_ = json.Unmarshal(body, &fields)
		filterValues = nodefilter.FromMap(fields)
	}
	if req.Limit <= 0 {
		req.Limit = 50
	}
	// The narrowing (filex 0.54, audit D6): kind, mime, dates, sizes,
	// folders, owner, hidden names - read from the query string on GET and
	// from the body on POST, applied to every candidate BEFORE the limit
	// counts it.
	crit, cerr := nodefilter.Parse(filterValues)
	if cerr != nil {
		writeBadFilter(w, cerr)
		return
	}
	narrow := newNarrowing(r.Context(), h.Store, h.ACL, crit)
	sc := search.ParseScope(req.Scope)
	// Root confinement. A token confined to one folder (a `root:` scope, put
	// on the context by confine.Middleware — this route is under /api/files)
	// must not receive hits from OUTSIDE that folder. This is the same ceiling
	// handlers/ai_ops.Search, ai_mcp's content search and the thumb endpoint
	// enforce, applied here with the same confine.Root.Within primitive rather
	// than a second copy of the rule. Each hit is dropped as it is collected —
	// BEFORE its searchResult (which carries the snippet) is ever appended — so
	// an out-of-root file's content snippet is never placed in the response.
	root, confined := confine.RootFrom(r.Context())
	storageNameForRoot := map[int64]string{}
	withinRoot := func(storageID int64, p string) bool {
		if !confined {
			return true
		}
		name, ok := storageNameForRoot[storageID]
		if !ok {
			if st, err := h.Store.GetStorage(r.Context(), storageID); err == nil && st != nil {
				name = st.Name
			}
			storageNameForRoot[storageID] = name
		}
		// An unresolved storage name yields "", which root.Within refuses — the
		// safe direction for an authorization check.
		return root.Within(name, p)
	}
	// rootRows counts the nodes inside the root, every node for an
	// unconfined caller. ⚠ `truncated` is judged by these alone: a page or a
	// window filled by hits outside the root told a confined caller that
	// files outside its folder match (filex #185). Rows the root holds back
	// do not make an answer "cut", any more than the tenant's or the ACL's.
	rootRows := func(nodes []*model.Node) int {
		if !confined {
			return len(nodes)
		}
		n := 0
		for _, node := range nodes {
			if node != nil && withinRoot(node.StorageID, node.Path) {
				n++
			}
		}
		return n
	}
	// `tag:` is a FILTER, not a search term (issue #15). It is parsed out
	// of the query string here and resolved against the database, which
	// is the only place tags are current — a tag copied into the search
	// document would go stale the moment somebody re-tagged a file
	// without touching it.
	parsed := search.ParseQuery(req.Query)
	tagFilter, tagged, err := resolveTagFilter(r.Context(), h.Store, parsed)
	if err != nil {
		writeInternal(w, r, "Search", err)
		return
	}
	// The tag filter and the narrowing travel to the index together.
	indexFilter := narrow.into(tagFilter)

	results := []searchResult{}
	// truncated: more matched than came back (see the response below).
	truncated := false
	// matched: how many rows satisfied the query before the page was cut -
	// the response's `total` (a lower bound while `truncated` is true).
	matched := 0
	switch {
	case parsed.HasTagFilter() && parsed.Text == "":
		// A bare `tag:x` is a listing, not a search: there is no text to
		// score, so the tagged nodes ARE the answer (newest first, the
		// order ListNodesByTagIDs already returns them in).
		for i, n := range tagged {
			if req.StorageID != 0 && n.StorageID != req.StorageID {
				continue
			}
			/* wiring:e2 — the marker file stays hidden in name search too, and so
			   does everything in filex's own directories (syspath.Hidden: the
			   desktop's open-with working copies were found by name, 2026-09-21) */
			if syspath.Unlisted(n.Name) || syspath.Hidden(n.Path) {
				continue
			}
			if !withinRoot(n.StorageID, n.Path) {
				continue
			}
			if !narrow.accepts(n) {
				continue
			}
			matched++
			results = append(results, searchResult{Node: n, ShownSize: shownSize{n}, Matched: search.MatchedName})
			if len(results) >= req.Limit {
				// Cut when a tagged node is left over - inside the root
				// (rootRows): one outside it is not this caller's to hint at.
				// With a narrowing, a leftover that the narrowing would turn
				// away is not a cut either.
				rest := tagged[i+1:]
				if narrow.active() {
					kept := make([]*model.Node, 0, len(rest))
					for _, m := range rest {
						if narrow.accepts(m) {
							kept = append(kept, m)
						}
					}
					rest = kept
				}
				truncated = rootRows(rest) > 0
				break
			}
		}
	case sc == search.ScopeMeaning:
		// The AI search. It judges every file by the caller's own eyes before
		// it compares one, so what comes back is already theirs to see; the
		// tenant and ACL gates below are asked again all the same.
		var ok bool
		if results, truncated, ok = h.byMeaning(w, r, meaningQuestion{
			text: parsed.Text, storage: req.StorageID, limit: req.Limit,
			accepts: func(n *model.Node) bool {
				return withinRoot(n.StorageID, n.Path) && tagFilterAccepts(tagFilter, n.ID) && narrow.accepts(n)
			},
		}); !ok {
			return
		}
		matched = len(results)
	case h.Index != nil:
		hits, more, serr := h.Index.SearchPage(r.Context(), parsed.Text, req.Limit, sc, indexFilter)
		if serr != nil {
			hits, more = nil, false
		}
		// The index returns at most `limit` hits; a full page is a cut answer
		// - a page full of hits inside the root, for a confined caller
		// (rootRows). With a narrowing, a candidate window Bleve filled is
		// one too: rows it turned away may have hidden matches past it.
		pageNodes := make([]*model.Node, 0, len(hits))
		for _, hit := range hits {
			pageNodes = append(pageNodes, narrow.node(hit.NodeID))
		}
		truncated = rootRows(pageNodes) >= req.Limit || (narrow.active() && more)
		for i, hit := range hits {
			n := pageNodes[i]
			if n != nil && (req.StorageID == 0 || n.StorageID == req.StorageID) {
				/* wiring:e2 — the marker file stays hidden in name search too, and so
				   does everything in filex's own directories (syspath.Hidden: the
				   desktop's open-with working copies were found by name, 2026-09-21) */
				if syspath.Unlisted(n.Name) || syspath.Hidden(n.Path) {
					continue
				}
				if !withinRoot(n.StorageID, n.Path) {
					continue
				}
				matched++
				results = append(results, searchResult{Node: n, ShownSize: shownSize{n}, Snippet: hit.Snippet, Matched: hit.Matched, Score: hit.Score})
			}
		}
	}
	// SQL LIKE fallback — name-only by nature, so a content-scoped query
	// never falls back (an index-less install has no content to search).
	//
	// It stays gated on a non-zero storage_id: an unscoped query the
	// index cannot answer would otherwise LIKE-scan every mount in the
	// deployment. That gate is deliberate and predates this change; it is
	// documented in docs/SEARCH.md and left alone here.
	//
	// ⚠ Ranked BEFORE it is cut to `limit`, twice over. The database ranks the
	// window it returns (its longest word: exact and prefix names first), and the
	// whole window is ranked here before `limit` rows are kept. This loop used
	// to stop at `limit` rows in `ORDER BY name` and rank only those, so with
	// a small limit the exact match was never among them.
	if len(results) == 0 && req.StorageID != 0 && parsed.Text != "" && sc != search.ScopeContent && sc != search.ScopeMeaning {
		plan := search.PlanFallback(parsed.Text)
		truncated = false
		window := narrowedWindow(narrow, req.Limit*search.FallbackOverFetch)
		// One row past the window: a row beyond it is the proof it was full.
		fallback, err := plan.Candidates(r.Context(), h.Store, req.StorageID, window+1)
		if err == nil {
			// Full when more rows came back than the window holds - rows
			// inside the root, for a confined caller (rootRows).
			truncated = rootRows(fallback) > window
			if len(fallback) > window {
				fallback = fallback[:window]
			}
			for _, n := range fallback {
				/* wiring:e2 — the marker file stays hidden in name search too, and so
				   does everything in filex's own directories (syspath.Hidden: the
				   desktop's open-with working copies were found by name, 2026-09-21) */
				if syspath.Unlisted(n.Name) || syspath.Hidden(n.Path) {
					continue
				}
				if !plan.Accepts(n.Name, n.Path) || !tagFilterAccepts(tagFilter, n.ID) {
					continue
				}
				if !withinRoot(n.StorageID, n.Path) {
					continue
				}
				// The narrowing before the page is cut, like the index's.
				if !narrow.accepts(n) {
					continue
				}
				results = append(results, searchResult{Node: n, ShownSize: shownSize{n}, Matched: search.MatchedName, Score: float64(plan.Score(n.Name, n.Path))})
			}
			sortByRank(results, plan)
			matched = len(results)
			if len(results) > req.Limit {
				truncated = true
				results = results[:req.Limit]
			}
		}
	}
	// Rows the tenant and RBAC filters below drop are not matches the caller
	// may count (`total`).
	countBefore := len(results)
	// Multi-tenant: drop hits in storages outside the caller's tenant. This is
	// the file-data (layer-1) confinement — an unfiltered search is the classic
	// cross-tenant leak (content, not just a name). No-op unless a scope is set.
	if scope, ok := tenant.FromContext(r.Context()); ok {
		kept := results[:0]
		for _, res := range results {
			if scope.CanAccessStorage(res.StorageID) {
				kept = append(kept, res)
			}
		}
		results = kept
	}

	// RBAC: drop hits the caller can't see (per-storage grants; cached).
	// Snippets ride on the hit, so a dropped hit drops its snippet too —
	// content search can never leak text the caller couldn't browse to.
	if h.ACL != nil {
		found := make([]*model.Node, len(results))
		for i := range results {
			found[i] = results[i].Node
		}
		rights, err := loadHitRights(r.Context(), h.Store, h.ACL, auth.UserFrom(r.Context()), found)
		if err != nil {
			writeInternal(w, r, "Search", err)
			return
		}
		kept := results[:0]
		for _, res := range results {
			if rights.sees(res.Node) {
				kept = append(kept, res)
			}
		}
		results = kept
		// A folder hit kept only on the way to a grant says the size and date
		// of what the caller can open below it, not its own (openable_sizes.go,
		// GitHub #149).
		hits := make([]*model.Node, len(results))
		for i := range results {
			hits[i] = results[i].Node
		}
		scopeNodes(r.Context(), h.ACL, rights.of, hits)
	}
	// Last, so nothing is looked up for a row the tenant or ACL gate is about
	// to drop — and so a dropped row can never leak the name of whoever owns
	// it.
	h.describeHits(r.Context(), results)
	roots := newE2eRoots(h.Store).withVaults(h.ACL)
	found := make([]*model.Node, len(results))
	for i := range results {
		found[i] = results[i].Node
	}
	plain := roots.plaintextAmong(r.Context(), h.PlainMarks, found)
	ids := make([]int64, 0, len(results))
	for i := range results {
		results[i].Plaintext = plain[results[i].ID]
		results[i].E2eRoot = roots.of(r.Context(), results[i].StorageID, results[i].Storage, results[i].Path)
		results[i].Encrypted = roots.encryptedOf(r.Context(), results[i].StorageID, results[i].Path, results[i].Type != model.NodeTypeDirectory)
		results[i].Kind = nodefilter.KindOf(results[i].Name, results[i].Mime, results[i].Type == model.NodeTypeDirectory)
		ids = append(ids, results[i].ID)
	}
	starred := starredAmong(r.Context(), h.Store, ids)
	for i := range results {
		results[i].Starred = starred[results[i].ID]
	}
	// `truncated`: more rows matched than came back — the index filled its
	// page, or the fallback filled its window or had more than `limit` left
	// after ranking. Rows the tenant or RBAC filters then dropped do not make
	// an answer "cut"; only the page and the window do.
	//
	// `total`: the rows that matched before the page was cut, less the ones
	// the tenant and RBAC filters dropped. Exact while `truncated` is false,
	// a lower bound while it is true - the server does not count past its
	// window.
	total := matched - (countBefore - len(results))
	if total < len(results) {
		total = len(results)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "truncated": truncated, "total": total})
}
