package handlers_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/brf-tech/filex/backend/internal/model"
)

func TestArchiveDragDrop(t *testing.T) {
	srv, client, _, tok := aiFixture(t)
	seedFiles(t, client, srv.URL, tok, map[string]string{"main://docs/sub/one.txt": "ONE", "main://docs/two.txt": "TWO"})
	paths := []string{"main://docs/sub", "main://docs/two.txt"}
	code, info := mintLink(t, client, srv.URL, tok, map[string]any{"paths": paths, "mode": "drag-zip"})
	require.Equal(t, 200, code, "%v", info)
	require.Equal(t, "drag-zip", info["mode"])
	require.Equal(t, float64(60), info["ttl_seconds"])
	require.Equal(t, "docs.zip", info["name"])
	require.Equal(t, float64(0), info["files"])
	seedFiles(t, client, srv.URL, tok, map[string]string{"main://docs/sub/late.txt": "LATE"})
	url := linkURL(t, info)
	resp, raw := fetchArchive(t, srv.URL, url)
	require.Equal(t, 200, resp.StatusCode, "%s", raw)
	require.Equal(t, "application/zip", resp.Header.Get("Content-Type"))
	require.Empty(t, resp.Header.Get("Content-Length"))
	got := openZip(t, raw)
	require.Equal(t, "LATE", got["sub/late.txt"])
	_, explicit := mintArchive(t, client, srv.URL, tok, paths)
	_, want := fetchArchive(t, srv.URL, linkURL(t, explicit))
	require.Equal(t, openZip(t, want), got)
	resp, _ = fetchArchive(t, srv.URL, url)
	require.Equal(t, 404, resp.StatusCode)
}

func TestArchiveDragRechecksFolderGrant(t *testing.T) {
	d := newRBACDrive(t)
	ctx := context.Background()
	grant, err := d.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: d.st.ID, PathPrefix: "Hukuk", UserID: d.ownerID, Level: model.GrantViewer})
	require.NoError(t, err)
	mint := func() string {
		code, raw := doReq(t, d.owner, http.MethodPost, d.base+"/api/files/archive/download", map[string]any{"paths": []string{"ekip://Hukuk"}, "mode": "drag-zip"})
		require.Equal(t, 200, code, "%s", raw)
		var info map[string]any
		require.NoError(t, json.Unmarshal(raw, &info))
		return linkURL(t, info)
	}
	resp, zip := fetchArchive(t, d.base, mint())
	require.Equal(t, 200, resp.StatusCode, "%s", zip)
	require.Equal(t, "GİZLİ", openZip(t, zip)["Hukuk/sözleşme.txt"])
	url := mint()
	require.NoError(t, d.store.DeleteFileGrant(ctx, grant.ID))
	require.NoError(t, d.store.DeleteFileGrant(ctx, d.grantID))
	resp, raw := fetchArchive(t, d.base, url)
	require.Equal(t, 403, resp.StatusCode, "%s", raw)
	resp, _ = fetchArchive(t, d.base, url)
	require.Equal(t, 404, resp.StatusCode)
}

func TestArchiveDragEndsWithSession(t *testing.T) {
	d := newRBACDrive(t)
	code, raw := doReq(t, d.owner, http.MethodPost, d.base+"/api/files/archive/download", map[string]any{"paths": []string{"ekip://Hukuk/sözleşme.txt"}, "mode": "drag-zip"})
	require.Equal(t, 200, code, "%s", raw)
	var info map[string]any
	require.NoError(t, json.Unmarshal(raw, &info))
	require.NoError(t, d.store.DeleteSessionsForUser(context.Background(), d.ownerID, ""))
	resp, raw := fetchArchive(t, d.base, linkURL(t, info))
	require.Equal(t, 403, resp.StatusCode, "%s", raw)
}
