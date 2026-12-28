package handlers_test

// A star and a "recently opened" are kept on a node id the caller sends, so
// both ask for the caller's own access to it, and the lists they fill show
// only what the caller may see now (GHSA-8j7x-6r68-rqg5).
//
// RED PROOF (before): SetStar and SetRecent asked the tenant and the token's
// root and not the account's grants, so any id was accepted; the lists then
// answered the node's name, its path and a signed thumbnail address, with
// `perm: "none"` beside them.

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

type metaDoor struct {
	*folderRowsFix
	h *handlers.Meta
}

func newMetaDoor(t *testing.T) *metaDoor {
	f := newFolderRowsFix(t)
	h := handlers.NewMeta(f.store)
	h.AttachACL(f.res)
	return &metaDoor{folderRowsFix: f, h: h}
}

func (d *metaDoor) post(u *model.User, serve http.HandlerFunc, body string) (int, string) {
	d.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/files/manager/x", strings.NewReader(body))
	rec := httptest.NewRecorder()
	serve(rec, req.WithContext(auth.WithUser(req.Context(), u)))
	return rec.Code, rec.Body.String()
}

func (d *metaDoor) star(u *model.User, id int64, on bool) (int, string) {
	return d.post(u, d.h.SetStar, `{"node_id":`+strconv.FormatInt(id, 10)+`,"starred":`+strconv.FormatBool(on)+`}`)
}

func (d *metaDoor) recent(u *model.User, id int64) (int, string) {
	return d.post(u, d.h.SetRecent, `{"node_id":`+strconv.FormatInt(id, 10)+`}`)
}

func (d *metaDoor) stars(u *model.User, id int64) bool {
	d.t.Helper()
	at, err := d.store.UserNodeMetaAt(d.ctx, u.ID, "starred", []int64{id})
	require.NoError(d.t, err)
	return len(at) == 1
}

const noSuchNode = int64(987654)

func TestStarRecent_AskForAccessToTheNode(t *testing.T) {
	d := newMetaDoor(t)
	u := d.user("bob@star.test", model.RoleUser)
	d.grant(d.proj, u, "projeler/acme", model.GrantViewer, true)

	mine := d.nodes["/projeler/acme/teklif.pdf"].ID
	code, body := d.star(u, mine, true)
	require.Equal(t, http.StatusOK, code, body)
	code, body = d.recent(u, mine)
	require.Equal(t, http.StatusOK, code, body)

	starMiss, starMissBody := d.star(u, noSuchNode, true)
	recentMiss, recentMissBody := d.recent(u, noSuchNode)
	assert.Equal(t, http.StatusNotFound, starMiss)
	assert.Equal(t, http.StatusNotFound, recentMiss)
	for _, p := range []string{"/projeler/gizli", "/projeler/gizli/maaşlar.xls", "/arşiv/eski.zip"} {
		code, body = d.star(u, d.nodes[p].ID, true)
		assert.Equal(t, starMiss, code, "star %s", p)
		assert.Equal(t, starMissBody, body, "star %s answers as an id that is nothing", p)
		assert.False(t, d.stars(u, d.nodes[p].ID), "star %s was kept", p)
		code, body = d.recent(u, d.nodes[p].ID)
		assert.Equal(t, recentMiss, code, "recent %s", p)
		assert.Equal(t, recentMissBody, body, "recent %s answers as an id that is nothing", p)
	}
}

func TestStar_TakenOffWithoutAccessTellsNothing(t *testing.T) {
	d := newMetaDoor(t)
	u := d.user("bob@unstar.test", model.RoleUser)
	d.grant(d.proj, u, "projeler/acme", model.GrantViewer, true)

	lost := d.nodes["/projeler/rapor.pdf"].ID
	require.NoError(t, d.store.SetUserNodeMeta(d.ctx, u.ID, lost, "starred", "1"))
	code, body := d.star(u, lost, false)
	assert.Equal(t, http.StatusOK, code, body)
	assert.False(t, d.stars(u, lost), "the star is gone")

	miss, missBody := d.star(u, noSuchNode, false)
	code, body = d.star(u, d.nodes["/projeler/gizli"].ID, false)
	assert.Equal(t, miss, code)
	assert.Equal(t, missBody, body, "never starred and not theirs: as an id that is nothing")

	code, body = d.star(u, d.nodes["/projeler/acme"].ID, false)
	assert.Equal(t, http.StatusOK, code, "taking off a star that is not there, on a file of theirs: %s", body)
}

// Stars and openings recorded before the check are in the database still.
func TestStarRecent_RowsRecordedEarlierDoNotShowWhatIsNotTheirs(t *testing.T) {
	d := newMetaDoor(t)
	u := d.user("bob@old.test", model.RoleUser)
	d.grant(d.proj, u, "projeler/acme", model.GrantViewer, true)
	admin := d.user("admin@old.test", model.RoleAdmin)
	off := d.storage("kapali", true)
	d.grant(off, u, "", model.GrantViewer, true)
	onOff := d.file(off, "/kapali.pdf", 5)
	off.Enabled = false
	require.NoError(t, d.store.UpdateStorage(d.ctx, off))

	ids := []int64{onOff.ID}
	for _, n := range d.nodes {
		ids = append(ids, n.ID)
		if n.Type == model.NodeTypeFile {
			require.NoError(t, d.store.UpsertThumbnail(d.ctx, &model.Thumbnail{NodeID: n.ID, State: "ready", StorageKey: "k"}))
		}
	}
	for _, id := range ids {
		for _, who := range []*model.User{u, admin} {
			require.NoError(t, d.store.SetUserNodeMeta(d.ctx, who.ID, id, "starred", "1"))
			require.NoError(t, d.store.SetUserNodeMeta(d.ctx, who.ID, id, "last_opened", "1758240000"))
		}
	}

	for name, serve := range map[string]func(http.ResponseWriter, *http.Request){"Starred": d.h.ListStarred, "Recent": d.h.ListRecent} {
		for _, sort := range []string{"", "size", "name"} {
			where := name + " sort=" + sort
			raw := d.get(u, serve, "/x?"+url.Values{"sort": {sort}}.Encode())
			rows := rawRows(t, raw, "nodes")
			var names []string
			for n := range rows {
				names = append(names, n)
			}
			assert.ElementsMatch(t, []string{"projeler", "acme", "ek", "teklif.pdf", "çizim.dwg"}, names, where)
			assert.Equal(t, "none", rows["projeler"]["perm"], "%s: the folder on the way is listed as the explorer lists it", where)
			assert.Contains(t, rows["teklif.pdf"], "thumb_url", "%s: a file of theirs keeps its picture", where)
			assert.Equal(t, 2, strings.Count(string(raw), "/api/files/thumb/"), "%s: a signed address for the two files of theirs and no other", where)

			assert.Len(t, rawRows(t, d.get(admin, serve, "/x?"+url.Values{"sort": {sort}}.Encode()), "nodes"), len(d.nodes),
				"%s: an administrator sees them all", where)
		}
	}
}
