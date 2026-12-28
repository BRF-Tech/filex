package handlers_test

// A row that may not tell its figures tells none, and a search's date bounds
// read the dates rows show (GitHub #149, task #399, fourth round).
//
// RED PROOF (before this round): a Starred file whose grant was taken away
// (since GHSA-8j7x-6r68-rqg5 not listed at all),
// and a folder on the way to a grant whose part could not be counted, said
// `size: 0` (the listing: 0 with size_partial, "at least 0"), a figure that
// is not the size; and "modified after / before" judged such a folder by its
// recorded date, the newest change in folders the person was never shown.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/model"
)

// rawRows decodes the rows under key as they came, so a key that is absent
// can be told from a key that is 0.
func rawRows(t *testing.T, body []byte, key string) map[string]map[string]any {
	t.Helper()
	var resp map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &resp), "body: %s", body)
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(resp[key], &rows), "body: %s", body)
	out := map[string]map[string]any{}
	for _, r := range rows {
		name, _ := r["basename"].(string)
		if name == "" {
			name, _ = r["name"].(string)
		}
		out[name] = r
	}
	return out
}

// saysNoFigure checks a row carries no size and no date at all.
func saysNoFigure(t *testing.T, row map[string]any, where string) {
	t.Helper()
	require.NotNil(t, row, "%s: the row is still listed", where)
	for _, k := range []string{"size", "size_partial", "last_modified", "backend_mtime", "db_mtime", "updated_at", "created_at"} {
		assert.NotContains(t, row, k, "%s: no %s, never a figure that is not the row's", where, k)
	}
}

func (f *folderRowsFix) get(u *model.User, serve func(http.ResponseWriter, *http.Request), target string) []byte {
	f.t.Helper()
	rec := httptest.NewRecorder()
	serve(rec, f.as(u, http.MethodGet, target))
	require.Equal(f.t, http.StatusOK, rec.Code, "%s: %s", target, rec.Body.String())
	return rec.Body.Bytes()
}

// A folder on the way to a grant whose part could not be counted says no
// figure on every surface that shows it, and is still listed.
func TestWithheld_APartThatCannotBeCountedSaysNoFigure(t *testing.T) {
	g := newGrantedUsageFix(t)
	f := newFolderRowsFixOn(g, failingStats{g.store})
	u := f.user("sayilamaz@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true)
	sid := strconv.FormatInt(f.proj.ID, 10)

	m := f.manager()
	saysNoFigure(t, rawRows(t, f.get(u, m.List, "/api/files/manager?"+url.Values{"action": {"index"}, "path": {"proj://"}}.Encode()), "files")["projeler"],
		"listing")
	saysNoFigure(t, rawRows(t, f.get(u, m.List, "/api/files/manager?"+url.Values{"action": {"search"}, "path": {"proj://"}, "filter": {"projeler"}}.Encode()), "files")["projeler"],
		"explorer search")
	saysNoFigure(t, rawRows(t, f.get(u, m.List, "/api/files/manager?storage="+sid), "nodes")["projeler"],
		"node list by parent")

	search := handlers.NewSearch(nil, f.store)
	search.AttachACL(f.res)
	saysNoFigure(t, rawRows(t, f.get(u, search.Search, "/api/files/search?q=projeler&storage_id="+sid), "results")["projeler"],
		"search page")

	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, f.nodes["/projeler"].ID, "starred", "1"))
	meta := handlers.NewMeta(f.store)
	meta.AttachACL(f.res)
	saysNoFigure(t, rawRows(t, f.get(u, meta.ListStarred, "/api/files/starred"), "nodes")["projeler"], "Starred")

	ai := handlers.NewAI(f.store, nil, nil, "")
	ai.AttachACL(f.res)
	got := rawRows(t, f.get(u, ai.Search, "/api/ai/search?"+url.Values{"path": {"proj://projeler/acme"}, "q": {"projeler"}}.Encode()), "entries")["projeler"]
	require.NotNil(t, got, "AI name search: still listed")
	assert.NotContains(t, got, "size", "AI name search: no size")
	assert.NotContains(t, got, "last_modified", "AI name search: no date")
}

// A file starred or opened while it was the person's, whose grant was then
// taken away, is not listed, in any order, and not counted where the server
// orders the list itself.
func TestWithheld_AFileYouCanNoLongerOpenIsNotListed(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("geri@rows.test", model.RoleUser)
	g := f.grant(f.proj, u, "projeler/rapor.pdf", model.GrantViewer, false)
	id := f.nodes["/projeler/rapor.pdf"].ID
	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, id, "starred", "1"))
	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, id, "last_opened", strconv.FormatInt(time.Now().Unix(), 10)))
	require.NoError(t, f.store.DeleteFileGrant(f.ctx, g.ID))
	f.grant(f.proj, u, "arşiv", model.GrantViewer, true) // still on the storage

	meta := handlers.NewMeta(f.store)
	meta.AttachACL(f.res)
	for name, serve := range map[string]func(http.ResponseWriter, *http.Request){"Starred": meta.ListStarred, "Recent": meta.ListRecent} {
		for _, sort := range []string{"", "size", "-modified"} {
			rows := rawRows(t, f.get(u, serve, "/api/files/meta?"+url.Values{"sort": {sort}}.Encode()), "nodes")
			assert.Empty(t, rows, name+" sort="+sort)
		}
	}
}

// What the person can open keeps its figures, an empty file its 0.
func TestWithheld_AnEmptyFileStillSaysZero(t *testing.T) {
	f := newFolderRowsFix(t)
	u := f.user("bos-dosya@rows.test", model.RoleUser)
	f.grant(f.proj, u, "arşiv", model.GrantViewer, true)
	empty := f.file(f.proj, "/arşiv/boş.txt", 0)
	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, empty.ID, "starred", "1"))
	require.NoError(t, f.store.SetUserNodeMeta(f.ctx, u.ID, f.nodes["/arşiv"].ID, "starred", "1"))

	meta := handlers.NewMeta(f.store)
	meta.AttachACL(f.res)
	rows := rawRows(t, f.get(u, meta.ListStarred, "/api/files/starred"), "nodes")
	require.Contains(t, rows["boş.txt"], "size")
	assert.EqualValues(t, 0, rows["boş.txt"]["size"])
	assert.EqualValues(t, 9000, rows["arşiv"]["size"])

	search := handlers.NewSearch(nil, f.store)
	search.AttachACL(f.res)
	hits := rawRows(t, f.get(u, search.Search, "/api/files/search?q=boş&storage_id="+strconv.FormatInt(f.proj.ID, 10)), "results")
	require.Contains(t, hits["boş.txt"], "size")
	assert.EqualValues(t, 0, hits["boş.txt"]["size"])
}

// A search's date bounds judge a folder on the way to a grant by the date its
// row shows, the newest of what the person holds below it.
func TestSearchDateBounds_ReadTheDateTheRowShows(t *testing.T) {
	f := newDatedFix(t)
	u := f.user("tarih-ara@rows.test", model.RoleUser)
	f.grant(f.proj, u, "projeler/acme", model.GrantViewer, true) // acme: 2026-01-10; projeler recorded 2026-11-30
	sid := strconv.FormatInt(f.proj.ID, 10)
	between := "2026-06-01"

	search := handlers.NewSearch(nil, f.store)
	search.AttachACL(f.res)
	m := f.manager()
	ai := handlers.NewAI(f.store, nil, nil, "")
	ai.AttachACL(f.res)
	surfaces := map[string]func(bound string) map[string]map[string]any{
		"search page": func(bound string) map[string]map[string]any {
			return rawRows(t, f.get(u, search.Search, "/api/files/search?q=projeler&storage_id="+sid+"&"+bound+"="+between), "results")
		},
		"explorer search": func(bound string) map[string]map[string]any {
			q := url.Values{"action": {"search"}, "path": {"proj://"}, "filter": {"projeler"}, bound: {between}}
			return rawRows(t, f.get(u, m.List, "/api/files/manager?"+q.Encode()), "files")
		},
		"AI name search": func(bound string) map[string]map[string]any {
			q := url.Values{"path": {"proj://projeler/acme"}, "q": {"projeler"}, bound: {between}}
			return rawRows(t, f.get(u, ai.Search, "/api/ai/search?"+q.Encode()), "entries")
		},
	}
	for name, ask := range surfaces {
		assert.NotContains(t, ask("modified_after"), "projeler",
			"%s: modified after %s - what you hold in it last changed on %s; the folder's own %s is in folders you were never shown",
			name, between, acmeChanged.Format(time.DateOnly), gizliChanged.Format(time.DateOnly))
		assert.Contains(t, ask("modified_before"), "projeler", "%s: modified before %s", name, between)
	}

	admin := f.user("admin@tarih-ara.test", model.RoleAdmin)
	rows := rawRows(t, f.get(admin, search.Search, "/api/files/search?q=projeler&storage_id="+sid+"&modified_after="+between), "results")
	assert.Contains(t, rows, "projeler", "whoever can open the folder is judged by its own date")
}
