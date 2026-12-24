package handlers_test

// A search whose answer needs the caller's rights, while those cannot be read:
// an error, and not one name the caller may not see. Every lookup a search
// makes is failed in turn, alone and with all after it.

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestSearch_NoResultsWhileTheCallersRightsCannotBeRead(t *testing.T) {
	ctx := context.Background()
	idx, err := search.Open(filepath.Join(t.TempDir(), "idx.bleve"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	broken := &dbtest.BrokenStore{}
	srv, _, store := testutil.NewTestServerWith(t, nil, func(d *api.Deps) {
		broken.Store = d.Store
		d.Store, d.Index = broken, idx
	})
	useProductionAuthChain(t, store)
	uid := dbtest.SeedUserWithRole(t, store, "arayan@test.local", "Kullanici-Parola-1", model.RoleUser)
	token := testutil.NewAPIToken(t, store, uid, "read")
	for _, name := range []string{"proj", "other"} {
		st, err := store.CreateStorage(ctx, &model.Storage{
			Name: name, Driver: "local", MountPath: "/" + name, SyncMode: model.SyncModePoll,
			SyncIntervalS: 900, Enabled: true, RBACEnabled: true,
		})
		require.NoError(t, err)
		for _, p := range []string{"/acik/rapor-open.txt", "/gizli/rapor-hidden.txt"} {
			n, err := store.CreateNode(ctx, &model.Node{
				StorageID: st.ID, Name: filepath.Base(p), Path: p, PathHash: pathkey.Hash(st.ID, p),
				Type: model.NodeTypeFile, SyncState: model.SyncStateSynced, Mime: "text/plain", Size: 1,
			})
			require.NoError(t, err)
			require.NoError(t, idx.IndexNode(ctx, n))
		}
		_, err = store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: "acik", IsDir: true, UserID: uid, Level: model.GrantViewer})
		require.NoError(t, err)
	}
	post := map[string]any{"query": "rapor", "scope": "all", "limit": 50}
	ask := func(url string) (int, string) {
		if url == "/api/files/search" {
			return fxJSON(t, http.MethodPost, srv.URL+url, token, post)
		}
		return fxJSON(t, http.MethodGet, srv.URL+url, token, nil)
	}

	for name, url := range map[string]string{
		"web":           "/api/files/search",
		"explorer":      "/api/files/manager?action=search&path=proj://&filter=rapor",
		"explorer, all": "/api/files/manager?action=search&path=&filter=rapor",
		"agent":         "/api/ai/search?path=proj://acik&q=rapor",
	} {
		t.Run(name, func(t *testing.T) {
			broken.Break(nil)
			code, body := ask(url)
			require.Equal(t, http.StatusOK, code, body)
			require.Contains(t, body, "rapor-open.txt")
			require.NotContains(t, body, "rapor-hidden.txt")
			refused := 0
			for _, method := range []string{"GetStorage", "ListFileGrantsByStorageUser"} {
				for _, once := range []bool{true, false} {
					for n := 1; ; n++ {
						require.Less(t, n, 50)
						broken.Break(func(m string, i int) bool { return m == method && (i == n || !once && i > n) })
						code, body := ask(url)
						if broken.Asked(method) < n {
							break
						}
						assert.NotContains(t, body, "rapor-hidden.txt", "%s %d (once %v) was not answered, and the search answered %d", method, n, once, code)
						assert.NotContains(t, body, "dbtest", "the cause reached the client")
						if code >= 500 {
							refused++
						}
					}
				}
			}
			assert.Positive(t, refused, "no failed lookup was said")
		})
	}
}
