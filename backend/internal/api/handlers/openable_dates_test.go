package handlers_test

// The date a row tells about something its reader cannot open whole, and the
// order such rows are listed in (GitHub #149, task #399, third round).
//
// RED PROOF (before this round): a folder on the way to a grant carried the
// folder's recorded date, the newest change anywhere in it, so when anything
// in the folders beside the grant changed could be read off it; and Starred /
// Recent sorted by size or date in the database by the recorded figures, so a
// folder's place in the list gave its hidden size away even where the row
// printed the person's own part.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/model"
)

var (
	acmeChanged  = time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	gizliChanged = time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC) // newer, and hidden
	arsivChanged = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
)

// dated is the fixture with the dates sync.RecomputeFolderSizes records: a
// folder's is the newest of everything in it.
func newDatedFix(t *testing.T) *folderRowsFix {
	f := newFolderRowsFix(t)
	for p, at := range map[string]time.Time{
		"/projeler":                   gizliChanged,
		"/projeler/acme":              acmeChanged,
		"/projeler/acme/teklif.pdf":   acmeChanged,
		"/projeler/acme/ek":           acmeChanged.Add(-time.Hour),
		"/projeler/acme/ek/çizim.dwg": acmeChanged.Add(-time.Hour),
		"/projeler/gizli":             gizliChanged,
		"/projeler/gizli/maaşlar.xls": gizliChanged,
		"/projeler/rapor.pdf":         gizliChanged.Add(-time.Hour),
		"/arşiv":                      arsivChanged,
		"/arşiv/eski.zip":             arsivChanged,
	} {
		at := at
		require.NoError(t, f.store.SetNodeMtime(f.ctx, f.nodes[p].ID, &at), p)
	}
	return f
}

// listingRow is one entry of an explorer listing, in the order it came.
type listingRow struct {
	Basename     string `json:"basename"`
	Size         int64  `json:"size"`
	LastModified *int64 `json:"last_modified"`
	Partial      bool   `json:"size_partial"`
}

func (f *folderRowsFix) listingRows(u *model.User, rel string, extra ...string) []listingRow {
	f.t.Helper()
	q := url.Values{"action": {"index"}, "path": {"proj://" + rel}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	rec := httptest.NewRecorder()
	f.manager().List(rec, f.as(u, http.MethodGet, "/api/files/manager?"+q.Encode()))
	require.Equal(f.t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	var body struct {
		Files []listingRow `json:"files"`
	}
	require.NoError(f.t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body.Files
}

func rowNames[T any](rows []T, name func(T) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = name(r)
	}
	return out
}

func rowNamed(t *testing.T, rows []listingRow, name string) listingRow {
	t.Helper()
	for _, r := range rows {
		if r.Basename == name {
			return r
		}
	}
	require.Failf(t, "no row", "%s in %v", name, rows)
	return listingRow{}
}

func TestFolderRows_TheDateIsTheNewestOfWhatYouCanOpen(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("tarih@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)
	f.grant(f.proj, u, "arşiv", model.GrantViewer, true)

	root := f.listingRows(u, "")
	projeler := rowNamed(t, root, "projeler")
	require.NotNil(t, projeler.LastModified)
	assert.Equal(t, acmeChanged.UnixMilli(), *projeler.LastModified,
		"the newest of what you can open in it - before this round the folder's own %s", gizliChanged)
	arsiv := rowNamed(t, root, "arşiv")
	require.NotNil(t, arsiv.LastModified)
	assert.Equal(t, arsivChanged.UnixMilli(), *arsiv.LastModified, "a folder you hold keeps its own date")

	// sort=modified orders by the dates the rows show.
	newestFirst := f.listingRows(u, "", "sort", "-modified")
	assert.Equal(t, []string{"arşiv", "projeler"}, rowNames(newestFirst, func(r listingRow) string { return r.Basename }),
		"by the recorded dates projeler (%s) would come first", gizliChanged)

	inside := rowNamed(t, f.listingRows(u, "projeler"), "acme")
	require.NotNil(t, inside.LastModified)
	assert.Equal(t, acmeChanged.UnixMilli(), *inside.LastModified)

	admin := f.user("admin@tarih.test", model.RoleAdmin)
	whole := rowNamed(t, f.listingRows(admin, ""), "projeler")
	require.NotNil(t, whole.LastModified)
	assert.Equal(t, gizliChanged.UnixMilli(), *whole.LastModified, "whoever can open the folder sees its own date")
}

func TestFolderRows_NothingDatedSaysNoDate(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("bos@rows.test", model.RoleUser)
	// A grant on a folder that is not catalogued (yet): nothing of it is
	// known, so nothing is said - not the folder's own date.
	f.grant(f.proj, u, "projeler/yeni", model.GrantViewer, true)

	row := rowNamed(t, f.listingRows(u, ""), "projeler")
	assert.Equal(t, int64(0), row.Size)
	assert.Nil(t, row.LastModified, "no date rather than the folder's %s", gizliChanged)
}

func TestFolderRows_AFigureThatCannotBeCountedHasNoDate(t *testing.T) {
	g := newGrantedUsageFix(t)
	f := newFolderRowsFixOn(g, failingStats{g.store})
	at := gizliChanged
	require.NoError(t, f.store.SetNodeMtime(f.ctx, f.nodes["/projeler"].ID, &at))
	u := f.user("mesgul@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)

	row := rowNamed(t, f.listingRows(u, ""), "projeler")
	assert.Nil(t, row.LastModified, "never the folder's own date")
}

// metaNode is a Starred / Recent row as the explorer reads it.
type metaNode struct {
	Name         string     `json:"name"`
	Size         int64      `json:"size"`
	BackendMtime *time.Time `json:"backend_mtime"`
	DBMtime      time.Time  `json:"db_mtime"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type metaPage struct {
	Nodes     []metaNode `json:"nodes"`
	Total     int        `json:"total"`
	Truncated bool       `json:"truncated"`
}

func (f *folderRowsFix) metaList(u *model.User, list func(*handlers.Meta, http.ResponseWriter, *http.Request), q url.Values) metaPage {
	f.t.Helper()
	h := handlers.NewMeta(f.store)
	h.AttachACL(f.res)
	rec := httptest.NewRecorder()
	list(h, rec, f.as(u, http.MethodGet, "/api/files/meta?"+q.Encode()))
	require.Equal(f.t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	var page metaPage
	require.NoError(f.t, json.Unmarshal(rec.Body.Bytes(), &page), "body: %s", rec.Body.String())
	return page
}

func metaName(n metaNode) string { return n.Name }

// Starred, sorted by size or date, is in the order of the figures its rows
// show: a folder's place in the list does not give its hidden size away.
func TestStarred_OrderIsByWhatYouCanOpen(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("sira@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)
	f.grant(f.proj, u, "arşiv", model.GrantViewer, true)
	for _, p := range []string{"/projeler", "/arşiv"} {
		require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, f.nodes[p].ID, "starred", "1"))
	}
	starred := (*handlers.Meta).ListStarred

	bySize := f.metaList(u, starred, url.Values{"sort": {"size"}})
	assert.Equal(t, []string{"projeler", "arşiv"}, rowNames(bySize.Nodes, metaName),
		"projeler holds %d bytes of yours, arşiv 9000: by the recorded %d projeler came last", acmeBytes, projelerSize)
	assert.Equal(t, acmeBytes, bySize.Nodes[0].Size)

	byDate := f.metaList(u, starred, url.Values{"sort": {"-modified"}})
	assert.Equal(t, []string{"arşiv", "projeler"}, rowNames(byDate.Nodes, metaName))
	require.NotNil(t, byDate.Nodes[1].BackendMtime)
	assert.True(t, acmeChanged.Equal(*byDate.Nodes[1].BackendMtime), "backend_mtime is the newest of your part")
	assert.True(t, acmeChanged.Equal(byDate.Nodes[1].DBMtime), "and so are the row's other change times")
	assert.True(t, acmeChanged.Equal(byDate.Nodes[1].UpdatedAt))

	// Paged, the page is cut from that order, and the total is the list's.
	first := f.metaList(u, starred, url.Values{"sort": {"size"}, "limit": {"1"}})
	assert.Equal(t, []string{"projeler"}, rowNames(first.Nodes, metaName))
	assert.Equal(t, 2, first.Total)
	assert.True(t, first.Truncated)
	second := f.metaList(u, starred, url.Values{"sort": {"size"}, "limit": {"1"}, "offset": {"1"}})
	assert.Equal(t, []string{"arşiv"}, rowNames(second.Nodes, metaName))
	assert.False(t, second.Truncated)
}

// Recent is the same list code: one check that it orders the same way.
func TestRecent_OrderIsByWhatYouCanOpen(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("son@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)
	f.grant(f.proj, u, "arşiv", model.GrantViewer, true)
	for _, p := range []string{"/projeler", "/arşiv"} {
		require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, f.nodes[p].ID, "last_opened", time.Now().UTC().Format(time.RFC3339)))
	}
	bySize := f.metaList(u, (*handlers.Meta).ListRecent, url.Values{"sort": {"size"}})
	assert.Equal(t, []string{"projeler", "arşiv"}, rowNames(bySize.Nodes, metaName))
}

// A file starred while it was the person's, whose grant was then taken away,
// is still listed (so it can be unstarred) but says nothing of itself.
func TestStarred_AFileYouCanNoLongerOpenSaysNothingOfItself(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("eski@rows.test", model.RoleUser)
	g := f.grant(f.proj, u, "projeler/rapor.pdf", model.GrantViewer, false)
	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, f.nodes["/projeler/rapor.pdf"].ID, "starred", "1"))
	require.NoError(t, f.store.DeleteFileGrant(f.ctx, g.ID))
	f.grant(f.proj, u, "arşiv", model.GrantViewer, true) // still on the storage

	page := f.metaList(u, (*handlers.Meta).ListStarred, url.Values{})
	require.Len(t, page.Nodes, 1)
	assert.Equal(t, int64(0), page.Nodes[0].Size, "not its 34 bytes")
	assert.Nil(t, page.Nodes[0].BackendMtime)
}
