package handlers_test

// Integration tests for the RBAC permissions + self-service token endpoints,
// exercised through the real router (auth middleware + confine + acl included).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// doReq is a tiny helper: method + JSON body → (status, raw response bytes).
func doReq(t *testing.T, client *http.Client, method, url string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// freshClient returns a new cookie-jar client so we can hold several logged-in
// principals at once.
func freshClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &http.Client{Jar: jar}
}

// createUser makes an account of the given role via the admin API and returns
// its id.
func createUser(t *testing.T, url string, admin *http.Client, email, pw, role string) int64 {
	t.Helper()
	st, raw := doReq(t, admin, http.MethodPost, url+"/api/admin/users",
		map[string]any{"email": email, "password": pw, "role": role})
	require.Equal(t, http.StatusOK, st, "create user %s: %s", email, raw)
	var u struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(raw, &u))
	require.NotZero(t, u.ID)
	return u.ID
}

func TestRBAC_Grants_And_SelfTokens(t *testing.T) {
	srv, adminClient, store := testutil.NewTestServer(t)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, adminClient, email, pw)

	// RBAC-enabled storage.
	st, raw := doReq(t, adminClient, http.MethodPost, srv.URL+"/api/admin/storages", model.Storage{
		Name:          "s1",
		Driver:        "local",
		MountPath:     "/data",
		ConfigJSON:    json.RawMessage(`{"root":"/tmp/filex-grants-test"}`),
		SyncMode:      model.SyncModePoll,
		SyncIntervalS: 900,
		Enabled:       true,
		RBACEnabled:   true,
	})
	require.Equal(t, http.StatusOK, st, "create storage: %s", raw)

	uid := createUser(t, srv.URL, adminClient, "u@test.local", "UserPass1!", model.RoleUser)
	vid := createUser(t, srv.URL, adminClient, "v@test.local", "ViewPass1!", model.RoleViewer)

	// Admin (owner-exempt) grants.
	st, raw = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
		map[string]any{"path": "s1://alfa", "user_id": uid, "level": "owner"})
	require.Equal(t, http.StatusOK, st, "grant owner: %s", raw)
	st, _ = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
		map[string]any{"path": "s1://beta", "user_id": vid, "level": "viewer"})
	require.Equal(t, http.StatusOK, st)

	// Viewer-account ceiling: cannot grant a viewer editor.
	st, _ = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
		map[string]any{"path": "s1://beta", "user_id": vid, "level": "editor"})
	assert.Equal(t, http.StatusBadRequest, st, "viewer account cannot get editor grant")

	// Admin global grants overview lists both.
	st, raw = doReq(t, adminClient, http.MethodGet, srv.URL+"/api/admin/grants", nil)
	require.Equal(t, http.StatusOK, st)
	var gl struct {
		Grants []map[string]any `json:"grants"`
	}
	require.NoError(t, json.Unmarshal(raw, &gl))
	assert.GreaterOrEqual(t, len(gl.Grants), 2, "admin sees all grants")

	// Permissions panel GET: owner-only. Admin (exempt) → 200.
	st, _ = doReq(t, adminClient, http.MethodGet, srv.URL+"/api/files/permissions?path=s1://alfa", nil)
	assert.Equal(t, http.StatusOK, st)

	// The 'user' account is OWNER on alfa → can read the panel there…
	userClient := freshClient(t)
	testutil.LoginAs(t, srv, userClient, "u@test.local", "UserPass1!")
	st, _ = doReq(t, userClient, http.MethodGet, srv.URL+"/api/files/permissions?path=s1://alfa", nil)
	assert.Equal(t, http.StatusOK, st, "owner reads its own permissions panel")
	// …but NOT on beta (no grant there).
	st, _ = doReq(t, userClient, http.MethodGet, srv.URL+"/api/files/permissions?path=s1://beta", nil)
	assert.Equal(t, http.StatusForbidden, st, "non-owner cannot read another path's panel")

	// Self-service tokens: user may mint read/write, never admin.
	st, _ = doReq(t, userClient, http.MethodPost, srv.URL+"/api/tokens",
		map[string]any{"label": "u", "scopes": "read,write"})
	assert.Equal(t, http.StatusCreated, st, "user read/write token ok")
	st, _ = doReq(t, userClient, http.MethodPost, srv.URL+"/api/tokens",
		map[string]any{"label": "esc", "scopes": "admin"})
	assert.Equal(t, http.StatusForbidden, st, "admin-scope self token rejected")

	// Viewer: read-only tokens only, and cannot read the permissions panel.
	viewClient := freshClient(t)
	testutil.LoginAs(t, srv, viewClient, "v@test.local", "ViewPass1!")
	st, _ = doReq(t, viewClient, http.MethodPost, srv.URL+"/api/tokens",
		map[string]any{"label": "vw", "scopes": "read,write"})
	assert.Equal(t, http.StatusForbidden, st, "viewer write token rejected")
	st, _ = doReq(t, viewClient, http.MethodPost, srv.URL+"/api/tokens",
		map[string]any{"label": "vr", "scopes": "read"})
	assert.Equal(t, http.StatusCreated, st, "viewer read token ok")
	st, _ = doReq(t, viewClient, http.MethodGet, srv.URL+"/api/files/permissions?path=s1://beta", nil)
	assert.Equal(t, http.StatusForbidden, st, "viewer cannot manage permissions")

	// Non-admin cannot hit the admin grants overview.
	st, _ = doReq(t, userClient, http.MethodGet, srv.URL+"/api/admin/grants", nil)
	assert.Equal(t, http.StatusForbidden, st)

	// share-mail names a LINK (share_mail.go): the admin may mail one on
	// beta (503 here since no SMTP is configured), the viewer, who manages no
	// link there, is refused.
	ctx := context.Background()
	s1, err := store.GetStorageByName(ctx, "s1")
	require.NoError(t, err)
	admin, err := store.GetUserByEmail(ctx, email)
	require.NoError(t, err)
	betaDoc, err := store.CreateNode(ctx, &model.Node{
		StorageID: s1.ID, Name: "b.txt", Path: "/beta/b.txt", PathHash: mutTestPathHash(s1.ID, "/beta/b.txt"),
		Type: model.NodeTypeFile, Size: 1,
	})
	require.NoError(t, err)
	link, err := share.NewService(store).Create(ctx, share.CreateOpts{NodeID: betaDoc.ID, CreatedBy: &admin.ID})
	require.NoError(t, err)
	st, _ = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions/share-mail",
		map[string]any{"share": link.Token, "email": "x@test.local"})
	assert.Equal(t, http.StatusServiceUnavailable, st, "admin share-mail: no SMTP → 503, not 403")
	st, _ = doReq(t, viewClient, http.MethodPost, srv.URL+"/api/files/permissions/share-mail",
		map[string]any{"share": link.Token, "email": "x@test.local"})
	assert.Equal(t, http.StatusForbidden, st, "viewer cannot share-mail")

	// is_dir is the ITEM's, read from the catalogue — not the request's
	// (C11a). A catalogued file asked for as a folder is a file grant; a
	// catalogued folder asked for as a file is a folder grant.
	_, err = store.CreateNode(context.Background(), &model.Node{
		StorageID: s1.ID, Name: "doc.txt", Path: "/alfa/doc.txt", PathHash: mutTestPathHash(s1.ID, "/alfa/doc.txt"),
		Type: model.NodeTypeFile, Size: 3,
	})
	require.NoError(t, err)
	_, err = store.CreateNode(context.Background(), &model.Node{
		StorageID: s1.ID, Name: "alt", Path: "/alfa/alt", PathHash: mutTestPathHash(s1.ID, "/alfa/alt"),
		Type: model.NodeTypeDirectory,
	})
	require.NoError(t, err)
	var fg struct {
		IsDir bool `json:"is_dir"`
	}
	st, raw = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
		map[string]any{"path": "s1://alfa/doc.txt", "user_id": uid, "level": "viewer", "is_dir": true})
	require.Equal(t, http.StatusOK, st, "file grant: %s", raw)
	require.NoError(t, json.Unmarshal(raw, &fg))
	assert.False(t, fg.IsDir, "a file's grant is a file grant whatever the request says")
	st, raw = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
		map[string]any{"path": "s1://alfa/alt", "user_id": uid, "level": "viewer", "is_dir": false})
	require.Equal(t, http.StatusOK, st, "folder grant: %s", raw)
	require.NoError(t, json.Unmarshal(raw, &fg))
	assert.True(t, fg.IsDir, "a folder's grant is a folder grant whatever the request says")

	// Task #403: a delete into the trash takes the grants with the item, to
	// its trash key. Every place that lists them shows them where the item
	// came from, marked in the trash, never at that key, and they can only
	// be removed: no new grant, no level change, no panel on a path in the
	// trash. Up to 0.63 the key was listed as the grant's path.
	t.Run("a grant on something in the trash is shown where the item came from", func(t *testing.T) {
		gamma, err := store.CreateNode(ctx, &model.Node{
			StorageID: s1.ID, Name: "gamma", Path: "/gamma", PathHash: mutTestPathHash(s1.ID, "/gamma"),
			Type: model.NodeTypeDirectory,
		})
		require.NoError(t, err)
		wid := createUser(t, srv.URL, adminClient, "w@test.local", "WhoPass1!", model.RoleUser)
		st, raw := doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
			map[string]any{"path": "s1://gamma", "user_id": wid, "level": "editor"})
		require.Equal(t, http.StatusOK, st, "grant: %s", raw)
		var given struct {
			ID int64 `json:"id"`
		}
		require.NoError(t, json.Unmarshal(raw, &given))
		crew, err := store.CreateGroup(ctx, &model.Group{Name: "crew"})
		require.NoError(t, err)
		crewGrant, err := store.CreateGroupFileGrant(ctx, &model.FileGrant{StorageID: s1.ID, PathPrefix: "gamma", IsDir: true, GroupID: crew.ID, Level: "viewer"})
		require.NoError(t, err)
		const key = ".filex-trash/1700000000-ab12cd__gamma"
		require.NoError(t, store.SoftDeleteAndRetag(ctx, gamma.ID, "/"+key, mutTestPathHash(s1.ID, "/"+key), "/gamma"))

		st, raw = doReq(t, adminClient, http.MethodGet, srv.URL+"/api/admin/grants", nil)
		require.Equal(t, http.StatusOK, st)
		assert.NotContains(t, string(raw), ".filex-trash", "Folder access names no trash key")
		require.NoError(t, json.Unmarshal(raw, &gl))
		seen := 0
		for _, g := range gl.Grants {
			if g["path_prefix"] != "gamma" {
				continue
			}
			seen++
			assert.Equal(t, "s1://gamma", g["path"])
			assert.Equal(t, true, g["in_trash"], "%v", g)
			assert.EqualValues(t, gamma.ID, g["trash_entry_id"], "the trash entry to open")
		}
		assert.Equal(t, 2, seen, "the person's and the group's")

		st, raw = doReq(t, adminClient, http.MethodGet, srv.URL+"/api/admin/groups/"+itoa64(crew.ID), nil)
		require.Equal(t, http.StatusOK, st, "%s", raw)
		assert.NotContains(t, string(raw), ".filex-trash", "a group's folders name no trash key")
		assert.Contains(t, string(raw), `"in_trash":true`)

		st, raw = doReq(t, adminClient, http.MethodPost, srv.URL+"/api/files/permissions",
			map[string]any{"path": "s1://" + key, "user_id": uid, "level": "viewer"})
		assert.Equal(t, http.StatusConflict, st, "no new grant in the trash: %s", raw)
		st, _ = doReq(t, adminClient, http.MethodPatch, srv.URL+"/api/files/permissions/"+itoa64(given.ID), map[string]any{"level": "viewer"})
		assert.Equal(t, http.StatusConflict, st, "no level change on a grant in the trash")
		st, _ = doReq(t, adminClient, http.MethodPatch, srv.URL+"/api/files/permissions/groups/"+itoa64(crewGrant.ID), map[string]any{"level": "editor"})
		assert.Equal(t, http.StatusConflict, st, "nor on a group's")
		st, _ = doReq(t, adminClient, http.MethodGet, srv.URL+"/api/files/permissions?path=s1://"+key, nil)
		assert.Equal(t, http.StatusConflict, st, "no panel on a path in the trash")

		whoClient := freshClient(t)
		testutil.LoginAs(t, srv, whoClient, "w@test.local", "WhoPass1!")
		st, raw = doReq(t, whoClient, http.MethodGet, srv.URL+"/api/files/manager/shared-with-me", nil)
		require.Equal(t, http.StatusOK, st, "%s", raw)
		var shared struct {
			Files    []map[string]any `json:"files"`
			Storages []string         `json:"storages"`
		}
		require.NoError(t, json.Unmarshal(raw, &shared))
		assert.Empty(t, shared.Files, "nothing live is shared with her")
		assert.Empty(t, shared.Storages, "nor is the storage")

		st, raw = doReq(t, adminClient, http.MethodDelete, srv.URL+"/api/admin/grants/"+itoa64(given.ID), nil)
		assert.Equal(t, http.StatusOK, st, "it can be removed: %s", raw)
		st, raw = doReq(t, adminClient, http.MethodDelete, srv.URL+"/api/admin/grants/groups/"+itoa64(crewGrant.ID), nil)
		assert.Equal(t, http.StatusOK, st, "a group's too: %s", raw)
	})
}
