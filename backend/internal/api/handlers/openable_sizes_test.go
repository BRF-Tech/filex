package handlers_test

// A folder row a person cannot open whole tells the size of what they CAN open
// below it (GitHub #149, task #399), on every surface that hands them the row.
//
// RED PROOF (0.63.0): somebody granted /projeler/acme saw the folder
// "projeler" on the way to it with the folder's recorded size, the total of
// everything in it (61,234 bytes here), so the size of /projeler/gizli, which
// they were never shown, could be read off it. Every test below that names a
// part fails there with that total.
//
// Socket-free like quota_storages_granted_test.go: the handlers are called with
// an httptest.ResponseRecorder and the person on the context.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// The recorded sizes are what sync.RecomputeFolderSizes stores: a folder's is
// the total of everything below it.
const (
	acmeBytes    = int64(1200 + 300)
	gizliBytes   = int64(59700)
	projelerSize = acmeBytes + gizliBytes + 34
)

// folderRowsFix is a storage whose folders have parents (the explorer lists
// by parent), and the handlers that show its folder rows.
type folderRowsFix struct {
	*grantedUsageFix
	proj  *model.Storage
	nodes map[string]*model.Node
	res   *acl.Resolver
}

func newFolderRowsFix(t *testing.T) *folderRowsFix {
	t.Helper()
	g := newGrantedUsageFix(t)
	return newFolderRowsFixOn(g, g.store)
}

// newFolderRowsFixOn seeds g's store and counts with counting (the store the
// ACL resolver asks; g's own unless a test wants it to fail).
func newFolderRowsFixOn(g *grantedUsageFix, counting db.Store) *folderRowsFix {
	f := &folderRowsFix{grantedUsageFix: g, nodes: map[string]*model.Node{}, res: acl.New(counting)}
	f.proj = f.storage("proj", true)
	f.tree(f.proj, map[string]int64{
		"/projeler":                   projelerSize,
		"/projeler/acme":              acmeBytes,
		"/projeler/acme/teklif.pdf":   1200,
		"/projeler/acme/ek":           300,
		"/projeler/acme/ek/çizim.dwg": 300,
		"/projeler/gizli":             gizliBytes,
		"/projeler/gizli/maaşlar.xls": gizliBytes,
		"/projeler/rapor.pdf":         34,
		"/arşiv":                      9000,
		"/arşiv/eski.zip":             9000,
	})
	return f
}

// tree catalogues paths with their parents, folders (no extension) first.
func (f *folderRowsFix) tree(st *model.Storage, sizes map[string]int64) {
	f.t.Helper()
	ordered := []string{
		"/projeler", "/arşiv", "/projeler/acme", "/projeler/gizli", "/projeler/acme/ek",
		"/projeler/acme/teklif.pdf", "/projeler/acme/ek/çizim.dwg", "/projeler/gizli/maaşlar.xls",
		"/projeler/rapor.pdf", "/arşiv/eski.zip",
	}
	for _, p := range ordered {
		size, ok := sizes[p]
		require.True(f.t, ok, p)
		typ := model.NodeTypeFile
		if path.Ext(p) == "" {
			typ = model.NodeTypeDirectory
		}
		n := &model.Node{
			StorageID: st.ID, Name: path.Base(p), Path: p, PathHash: pathkey.Hash(st.ID, p),
			StorageKey: p, Type: typ, Size: size,
		}
		if parent, ok := f.nodes[path.Dir(p)]; ok {
			n.ParentID = &parent.ID
		}
		made, err := f.store.CreateNode(f.ctx, n)
		require.NoError(f.t, err, "seed %s", p)
		f.nodes[p] = made
	}
}

func (f *folderRowsFix) as(u *model.User, method, target string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	return req.WithContext(auth.WithUser(req.Context(), u))
}

func (f *folderRowsFix) manager() *handlers.Manager {
	h := handlers.NewManager(f.store, nil)
	h.AttachACL(f.res)
	return h
}

// sizes decodes rows (name → size) from a JSON array under key.
func sizesOf(t *testing.T, body []byte, key string) map[string]int64 {
	t.Helper()
	var resp map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &resp), "body: %s", body)
	var rows []struct {
		Name     string `json:"name"`
		Basename string `json:"basename"`
		Size     int64  `json:"size"`
		Partial  bool   `json:"size_partial"`
	}
	require.NoError(t, json.Unmarshal(resp[key], &rows), "body: %s", body)
	out := map[string]int64{}
	for _, r := range rows {
		name := r.Basename
		if name == "" {
			name = r.Name
		}
		out[name] = r.Size
	}
	return out
}

// listing is the explorer's folder list of rel as u: name → size.
func (f *folderRowsFix) listing(u *model.User, rel string, extra ...string) map[string]int64 {
	f.t.Helper()
	q := url.Values{"action": {"index"}, "path": {"proj://" + rel}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	rec := httptest.NewRecorder()
	f.manager().List(rec, f.as(u, http.MethodGet, "/api/files/manager?"+q.Encode()))
	require.Equal(f.t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	return sizesOf(f.t, rec.Body.Bytes(), "files")
}

func TestFolderRows_AFolderOnTheWayToAGrantShowsWhatYouCanOpen(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("ayse@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	root := f.listing(u, "")
	assert.Equal(t, map[string]int64{"projeler": acmeBytes}, root,
		"the folder on the way says what of it you can open - on 0.63.0 its whole %d", projelerSize)

	inside := f.listing(u, "projeler")
	assert.Equal(t, map[string]int64{"acme": acmeBytes}, inside, "the folder you hold keeps its own size")

	// `sort=size` orders by the figure the rows show, not by the one they
	// no longer show.
	sorted := f.listing(u, "", "sort", "size")
	assert.Equal(t, acmeBytes, sorted["projeler"])
}

func TestFolderRows_SeveralPartsAddUpEachOnce(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("can@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)
	f.grant(f.proj, u, "projeler/acme/ek", model.GrantEditor, true) // inside the one above
	f.grant(f.proj, u, "projeler/gizli/maaşlar.xls", model.GrantViewer, false)

	assert.Equal(t, map[string]int64{"projeler": acmeBytes + gizliBytes}, f.listing(u, ""),
		"two parts of one folder add up, the nested grant once, the 34 bytes beside them not at all")
	assert.Equal(t, map[string]int64{"acme": acmeBytes, "gizli": gizliBytes}, f.listing(u, "projeler"),
		"and one level down, the folder holding only the granted file says that file")
}

func TestFolderRows_WhoeverCanOpenTheFolderSeesItsTotal(t *testing.T) {
	f := newFolderRowsFix(t)
	admin := f.user("admin@rows.test", model.RoleAdmin)
	assert.Equal(t, map[string]int64{"projeler": projelerSize, "arşiv": 9000}, f.listing(admin, ""))

	whole := f.user("whole@rows.test", model.RoleUser)
	f.grant(f.proj, whole, "projeler", model.GrantViewer, true)
	assert.Equal(t, map[string]int64{"projeler": projelerSize}, f.listing(whole, ""),
		"a grant on the folder itself: its total is theirs")

	root := f.user("root@rows.test", model.RoleUser)
	f.grant(f.proj, root, "", model.GrantViewer, true)
	assert.Equal(t, map[string]int64{"projeler": projelerSize, "arşiv": 9000}, f.listing(root, ""))
}

func TestFolderRows_RBACOffStorageIsUnchanged(t *testing.T) {
	g := newGrantedUsageFix(t)
	f := &folderRowsFix{grantedUsageFix: g, nodes: map[string]*model.Node{}, res: acl.New(g.store)}
	f.proj = f.storage("proj", false)
	f.tree(f.proj, map[string]int64{
		"/projeler": projelerSize, "/projeler/acme": acmeBytes, "/projeler/acme/teklif.pdf": 1200,
		"/projeler/acme/ek": 300, "/projeler/acme/ek/çizim.dwg": 300, "/projeler/gizli": gizliBytes,
		"/projeler/gizli/maaşlar.xls": gizliBytes, "/projeler/rapor.pdf": 34, "/arşiv": 9000, "/arşiv/eski.zip": 9000,
	})
	u := f.user("anyone@rows.test", model.RoleUser)
	assert.Equal(t, map[string]int64{"projeler": projelerSize, "arşiv": 9000}, f.listing(u, ""))
}

// failingStats is a store whose subtree count fails: the database is busy.
type failingStats struct{ db.Store }

func (failingStats) StatsUnder(context.Context, int64, string) (int64, int64, error) {
	return 0, 0, errors.New("database is locked")
}

func TestFolderRows_AFigureThatCannotBeCountedIsNotTheTotal(t *testing.T) {
	g := newGrantedUsageFix(t)
	f := newFolderRowsFixOn(g, failingStats{g.store})
	u := f.user("busy@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	rec := httptest.NewRecorder()
	f.manager().List(rec, f.as(u, http.MethodGet, "/api/files/manager?action=index&path="+url.QueryEscape("proj://")))
	require.Equal(t, http.StatusOK, rec.Code, "the listing still answers: body %s", rec.Body.String())
	var body struct {
		Files []map[string]any `json:"files"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Files, 1, "the row is still listed")
	assert.NotContains(t, body.Files[0], "size", "never the folder's total, nor a 0 that is not the size")
	assert.NotContains(t, body.Files[0], "size_partial", "nor \"at least 0\"")
}

// The explorer's own search (?action=search) shows the same folder row.
func TestFolderRows_ExplorerSearch(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("ara@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	rec := httptest.NewRecorder()
	q := url.Values{"action": {"search"}, "path": {"proj://"}, "filter": {"projeler"}}
	f.manager().List(rec, f.as(u, http.MethodGet, "/api/files/manager?"+q.Encode()))
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	got := sizesOf(t, rec.Body.Bytes(), "files")
	require.Contains(t, got, "projeler", "body: %s", rec.Body.String())
	assert.Equal(t, acmeBytes, got["projeler"])
}

// The node list by parent (?storage=&parent=, the admin pages and older
// clients) shows the same folder row.
func TestFolderRows_NodeListByParent(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("liste@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	rec := httptest.NewRecorder()
	f.manager().List(rec, f.as(u, http.MethodGet, "/api/files/manager?storage="+strconv.FormatInt(f.proj.ID, 10)))
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	got := sizesOf(t, rec.Body.Bytes(), "nodes")
	assert.Equal(t, map[string]int64{"projeler": acmeBytes}, got)
}

// The search page (/api/files/search) shows the same folder row.
func TestFolderRows_SearchPage(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("arama@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	h := handlers.NewSearch(nil, f.store)
	h.AttachACL(f.res)
	rec := httptest.NewRecorder()
	// Without a search index the page answers a search of one storage.
	h.Search(rec, f.as(u, http.MethodGet, "/api/files/search?q=projeler&storage_id="+strconv.FormatInt(f.proj.ID, 10)))
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	got := sizesOf(t, rec.Body.Bytes(), "results")
	require.Contains(t, got, "projeler", "body: %s", rec.Body.String())
	assert.Equal(t, acmeBytes, got["projeler"])
}

// Starred (and Recent, and tagged lists: Meta.rows) show the same folder row:
// here a folder starred while it was the person's whole.
func TestFolderRows_Starred(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("yildiz@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)
	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, f.nodes["/projeler"].ID, "starred", "1"))

	h := handlers.NewMeta(f.store)
	h.AttachACL(f.res)
	rec := httptest.NewRecorder()
	h.ListStarred(rec, f.as(u, http.MethodGet, "/api/files/starred"))
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	got := sizesOf(t, rec.Body.Bytes(), "nodes")
	assert.Equal(t, map[string]int64{"projeler": acmeBytes}, got)
}

// The AI name search (/api/ai/search, the MCP file_search's name half) shows
// the same folder row. It is asked from a folder the person can open, and its
// name half looks through the whole storage.
func TestFolderRows_AINameSearch(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("ai@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	h := handlers.NewAI(f.store, nil, nil, "")
	h.AttachACL(f.res)
	rec := httptest.NewRecorder()
	q := url.Values{"path": {"proj://projeler/acme"}, "q": {"projeler"}}
	h.Search(rec, f.as(u, http.MethodGet, "/api/ai/search?"+q.Encode()))
	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	got := sizesOf(t, rec.Body.Bytes(), "entries")
	require.Contains(t, got, "projeler", "body: %s", rec.Body.String())
	assert.Equal(t, acmeBytes, got["projeler"])
}
