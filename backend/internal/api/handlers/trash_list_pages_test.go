package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// A member's trash listing counts, and pages through, the entries the member
// may see — not the store's rows around them.
//
// RED PROOF (lesson #413, 2026-09-26): the rows were paged in SQL and judged
// afterwards, and `total` was set to the page's length after the judging. A
// member with a grant on Ekip, whose 30 deletes are interleaved with 30 in
// Gizli, got 12 entries and total 12 on the first page of 25 — no pager — and
// the second page (offset 25) started 25 rows into the STORE's order: most of
// Ekip's entries were never reachable.
func TestTrashList_AMembersPagesReachEveryEntryTheyMaySee(t *testing.T) {
	q := newQueueRig(t)
	q.th.AttachACL(acl.New(q.store))
	q.dir(t, "Ekip")
	q.dir(t, "Gizli")
	var rels []string
	for i := 0; i < 30; i++ {
		for _, dir := range []string{"Ekip", "Gizli"} {
			rel := fmt.Sprintf("%s/%02d.txt", dir, i)
			q.file(t, rel, "x")
			rels = append(rels, rel)
		}
	}
	trashedIDs := q.trashed(t, rels...)
	member := seedSharedUser(t, q.store, "uye@filex.test", "TestUserPass!1")
	grant(t, q.store, q.st, member, "Ekip", model.GrantEditor, true)

	page := func(offset int) (ids []float64, total int) {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/files/manager/trash?limit=25&offset=%d", offset), nil)
		rec := httptest.NewRecorder()
		q.th.List(rec, req.WithContext(auth.WithUser(context.Background(), member)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Entries []map[string]any `json:"entries"`
			Total   int              `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		for _, e := range body.Entries {
			assert.Contains(t, e["path"], "/Ekip/", "an entry the member may not see was listed")
			ids = append(ids, e["id"].(float64))
		}
		return ids, body.Total
	}

	first, total1 := page(0)
	second, total2 := page(25)
	assert.Equal(t, 30, total1, "the count must be every entry the member may see")
	assert.Equal(t, 30, total2)
	assert.Len(t, first, 25)
	assert.Len(t, second, 5)
	seen := map[float64]int{}
	for _, id := range append(first, second...) {
		seen[id]++
	}
	assert.Len(t, seen, 30, "every entry once across the two pages")
	for id, n := range seen {
		assert.Equal(t, 1, n, "entry %v came twice", id)
	}

	// ?id= is one entry, judged as the list judges it (task #403: the link
	// beside a grant on something in the trash). Up to 0.63 it was not read,
	// and the whole first page came back.
	one := func(id int64) []map[string]any {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/files/manager/trash?id=%d", id), nil)
		rec := httptest.NewRecorder()
		q.th.List(rec, req.WithContext(auth.WithUser(context.Background(), member)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Entries []map[string]any `json:"entries"`
			Total   int              `json:"total"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, len(body.Entries), body.Total)
		return body.Entries
	}
	got := one(int64(first[3]))
	require.Len(t, got, 1, "the entry asked for")
	assert.Equal(t, first[3], got[0]["id"])
	require.Equal(t, "Gizli/07.txt", rels[15])
	assert.Empty(t, one(trashedIDs[15]), "an entry the member may not see is not shown for being asked for")
}

// An encrypted folder deleted as a whole is one row of the trash (#706): its
// key file and its files come back with it and with nothing else. What was
// deleted from inside it earlier is an entry of its own, and an ordinary
// folder's contents are listed as they were.
//
// Break: make sealedInTrash answer false.
func TestTrashList_AnEncryptedFolderIsOneRow(t *testing.T) {
	q := newQueueRig(t)
	q.th.AttachACL(acl.New(q.store))
	for _, d := range []string{"Kasa", "Kasa/alt", "Duz", "Dis", "Dis/Gizli"} {
		q.dir(t, d)
	}
	for _, rel := range []string{
		"Kasa/.filex-e2e.json", "Kasa/bir.bin", "Kasa/alt/iki.bin", "Kasa/once.bin",
		"Duz/a.txt", "Dis/b.txt", "Dis/Gizli/.filex-e2e.json", "Dis/Gizli/uc.bin",
	} {
		q.file(t, rel, "x")
	}
	row, err := q.store.GetNodeByPath(context.Background(), q.st.ID, pathkey.Hash(q.st.ID, "/Kasa/bir.bin"))
	require.NoError(t, err)
	q.trashed(t, "Kasa/once.bin")
	q.trashed(t, "Kasa", "Duz", "Dis")

	list := func(u *model.User, query string) (paths []string, total int, bytes int64) {
		req := httptest.NewRequest(http.MethodGet, "/api/files/manager/trash"+query, nil)
		rec := httptest.NewRecorder()
		q.th.List(rec, req.WithContext(auth.WithUser(context.Background(), u)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body struct {
			Entries []struct {
				Path string `json:"path"`
			} `json:"entries"`
			Total int   `json:"total"`
			Bytes int64 `json:"total_bytes"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		for _, e := range body.Entries {
			paths = append(paths, strings.Trim(e.Path, "/"))
		}
		return paths, body.Total, body.Bytes
	}
	admin := &model.User{ID: 1, Role: model.RoleAdmin}
	paths, total, bytes := list(admin, "")
	assert.ElementsMatch(t, []string{"Kasa", "Kasa/once.bin", "Duz", "Duz/a.txt", "Dis", "Dis/b.txt", "Dis/Gizli"}, paths)
	assert.Equal(t, 7, total)
	assert.EqualValues(t, 8, bytes, "what the folder holds still counts")

	paths, _, _ = list(admin, fmt.Sprintf("?id=%d", row.ID))
	assert.Equal(t, []string{"Kasa/bir.bin"}, paths, "asked for by id")
}
