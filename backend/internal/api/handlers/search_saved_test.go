package handlers_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

func TestSavedSearchesPersonal(t *testing.T) {
	pf := newPermFix(t)
	me := pf.AdminA
	other := loginSession(t, pf.URL, "member@alpha.test", mtUserPass)
	base := pf.URL + "/api/files/saved-searches"
	payload := map[string]any{"name": "Reports", "query": "report tag:blue", "filters": map[string]any{"type": "pdf"}, "scope": "all", "target": "test://"}
	status, body := sessionJSON(t, me, http.MethodPost, base, payload)
	require.Equal(t, 201, status, body)
	var row db.SavedSearch
	require.NoError(t, json.Unmarshal([]byte(body), &row))
	require.NotEmpty(t, row.ID)
	url := base + "/" + row.ID
	status, body = sessionJSON(t, other, http.MethodGet, base, nil)
	require.Equal(t, 200, status, body)
	require.JSONEq(t, `{"searches":[]}`, body)
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		status, body = sessionJSON(t, other, method, url, payload)
		require.Equal(t, 404, status, body)
	}
	payload["name"] = "New reports"
	status, body = sessionJSON(t, me, http.MethodPut, url, payload)
	require.Equal(t, 200, status, body)
	status, body = sessionJSON(t, me, http.MethodGet, base, nil)
	require.Equal(t, 200, status, body)
	var got struct {
		Searches []db.SavedSearch `json:"searches"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &got))
	require.Len(t, got.Searches, 1)
	row.Name = "New reports"
	require.Equal(t, row, got.Searches[0])
	require.JSONEq(t, `{"type":"pdf"}`, string(row.Filters))
	// By meaning (the AI search) is a scope like the others; whether it is on
	// is asked when the search is run.
	payload["scope"] = "meaning"
	status, body = sessionJSON(t, me, http.MethodPut, url, payload)
	require.Equal(t, 200, status, body)
	payload["scope"] = "bogus"
	status, _ = sessionJSON(t, me, http.MethodPost, base, payload)
	require.Equal(t, 400, status)
	status, body = sessionJSON(t, me, http.MethodDelete, url, nil)
	require.Equal(t, 204, status, body)
	status, _ = sessionJSON(t, me, http.MethodDelete, url, nil)
	require.Equal(t, 404, status)
}

// Saved searches are personal state, like stars and view preferences
// (token_verbs_test.go → readLevelMutations): a person's own key with `read`
// alone saves, renames and removes them, and still needs `read` to reach
// them at all.
func TestSavedSearches_AReadKeyKeepsThem(t *testing.T) {
	f := newMTFix(t, false)
	uid := userIDOf(t, f, "member@alpha.test")
	base := f.URL + "/api/files/saved-searches"
	readKey := draftTestToken(t, f, uid, model.TokenKindUser, "read")
	payload := `{"name":"Reports","query":"report","scope":"name"}`

	status, body := fxReq(t, http.MethodPost, base, readKey, strings.NewReader(payload), "application/json")
	require.Equal(t, http.StatusCreated, status, body)
	var row db.SavedSearch
	require.NoError(t, json.Unmarshal([]byte(body), &row))
	require.NotEmpty(t, row.ID)
	status, body = fxReq(t, http.MethodPut, base+"/"+row.ID, readKey,
		strings.NewReader(`{"name":"New reports","query":"report","scope":"name"}`), "application/json")
	require.Equal(t, http.StatusOK, status, body)
	status, body = fxReq(t, http.MethodDelete, base+"/"+row.ID, readKey, nil, "")
	require.Equal(t, http.StatusNoContent, status, body)

	noRead := draftTestToken(t, f, uid, model.TokenKindUser, "write,delete,mcp")
	status, body = fxReq(t, http.MethodPost, base, noRead, strings.NewReader(payload), "application/json")
	assert.Equal(t, http.StatusForbidden, status, body)
	assert.Contains(t, body, "token missing scope: read")
}

// #224 - the explorer reads `saved_searches` from capabilities to decide
// whether to ask /saved-searches at all, so the answer has to be the
// endpoint's own rule. A person (a session, or their own token) is told true
// and gets a list; an app token and a token confined to a folder are told
// false and refused, and an explorer that was told false never asks (it
// keeps the browser's own list). Nobody signed in is told false too, and is
// offered no drag ZIP, which is minted for a session (#235).
func TestSavedSearches_CapabilitySaysWhoMayAsk(t *testing.T) {
	f := newMTFix(t, false)
	newDocFolder(t, f, f.A, "Docs")
	uid := userIDOf(t, f, "member@alpha.test")
	caps := f.URL + "/api/files/capabilities"
	list := f.URL + "/api/files/saved-searches"

	status, body := mtGet(t, f.A, caps)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, `"saved_searches":true`)
	assert.Contains(t, body, `"drag_zip":{"max_paths":20000}`)
	status, body = mtGet(t, f.A, list)
	require.Equal(t, http.StatusOK, status, body)

	own := draftTestToken(t, f, uid, model.TokenKindUser, fullScopes)
	status, body = fxReq(t, "GET", caps, own, nil, "")
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, body, `"saved_searches":true`, "a person's own token")
	status, body = fxReq(t, "GET", list, own, nil, "")
	require.Equal(t, http.StatusOK, status, body)

	app := draftTestToken(t, f, uid, model.TokenKindApp, fullScopes)
	confined := draftTestToken(t, f, uid, model.TokenKindUser, fullScopes+",root:alpha://Docs")
	for who, tok := range map[string]string{"app token": app, "confined token": confined} {
		status, body := fxReq(t, "GET", caps, tok, nil, "")
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, body, `"saved_searches":false`, "%s was told it may ask", who)
		assert.NotContains(t, body, `"saved_searches":true`, who)
		status, body = fxReq(t, "GET", list, tok, nil, "")
		assert.Equal(t, http.StatusForbidden, status, "%s: %s", who, body)
	}

	resp, err := http.Get(caps)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, string(raw), `"saved_searches":false`, "nobody signed in")
	assert.NotContains(t, string(raw), `"drag_zip"`, "nobody signed in")
}
