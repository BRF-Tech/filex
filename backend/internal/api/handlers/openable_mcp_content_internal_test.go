package handlers

// The MCP content search (file_search with content on) shows a folder on the
// way to a grant with the figures of what the caller holds in it (GitHub
// #149, task #399).
//
// RED PROOF (before the fourth round): its index half read each hit's row
// afresh and printed the folder's own size and date, and that hit took the
// place of the name half's scoped entry for the same path.

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestMCPContentSearch_AFolderOnTheWayToAGrantShowsWhatYouCanOpen(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "proj", Driver: "local", MountPath: "/data/proj", ConfigJSON: json.RawMessage(`{"root":"/data/proj"}`),
		SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true, RBACEnabled: true,
	})
	require.NoError(t, err)

	acmeAt := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	hiddenAt := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	nodes := map[string]*model.Node{}
	for _, row := range []struct {
		p    string
		dir  bool
		size int64
		at   time.Time
	}{
		{"/projeler", true, 61234, hiddenAt},
		{"/projeler/acme", true, 1500, acmeAt},
		{"/projeler/acme/teklif.pdf", false, 1500, acmeAt},
		{"/projeler/gizli", true, 59734, hiddenAt},
		{"/projeler/gizli/maaşlar.xls", false, 59734, hiddenAt},
	} {
		typ := model.NodeTypeFile
		if row.dir {
			typ = model.NodeTypeDirectory
		}
		n := &model.Node{StorageID: st.ID, Name: path.Base(row.p), Path: row.p, PathHash: pathkey.Hash(st.ID, row.p),
			StorageKey: row.p, Type: typ, Size: row.size}
		if parent, ok := nodes[path.Dir(row.p)]; ok {
			n.ParentID = &parent.ID
		}
		made, cerr := store.CreateNode(ctx, n)
		require.NoError(t, cerr, row.p)
		at := row.at
		require.NoError(t, store.SetNodeMtime(ctx, made.ID, &at))
		nodes[row.p] = made
	}

	u, err := store.CreateUser(ctx, "icerik@rows.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	_, err = store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: "projeler/acme", IsDir: true, UserID: u.ID, Level: model.GrantViewer})
	require.NoError(t, err)

	idx, err := search.Open(filepath.Join(t.TempDir(), "idx.bleve"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	for _, n := range nodes {
		got, gerr := store.GetNode(ctx, n.ID)
		require.NoError(t, gerr)
		require.NoError(t, idx.IndexNode(ctx, got))
	}

	ops := newAIOps(store, nil, nil, "")
	ops.acl = acl.New(store)
	entries, err := mcpSearch(auth.WithUser(ctx, u), ops, idx, "proj://projeler/acme", "projeler", true, url.Values{})
	require.NoError(t, err)

	var folder *mcpSearchEntry
	for i := range entries {
		if entries[i].Name == "projeler" {
			folder = &entries[i]
		}
	}
	require.NotNil(t, folder, "entries: %+v", entries)
	require.NotNil(t, folder.Size)
	assert.Equal(t, int64(1500), *folder.Size, "what you hold in it, not the folder's 61234")
	assert.Equal(t, acmeAt.UnixMilli(), folder.LastModified, "and the newest of it, not the folder's %s", hiddenAt)
}

// While the caller's rights cannot be read the content search answers with an
// error: no name, and no snippet of a text, that nobody checked.
func TestMCPContentSearch_NothingWhileTheCallersRightsCannotBeRead(t *testing.T) {
	ctx := context.Background()
	_, raw := dbtest.NewTestDB(t)
	store := &dbtest.BrokenStore{Store: raw}
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "proj", Driver: "local", MountPath: "/data/proj", ConfigJSON: json.RawMessage(`{"root":"/data/proj"}`),
		SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true, RBACEnabled: true,
	})
	require.NoError(t, err)
	idx, err := search.Open(filepath.Join(t.TempDir(), "idx.bleve"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = idx.Close() })
	for _, p := range []string{"/acik/rapor-open.txt", "/gizli/rapor-hidden.txt"} {
		n, cerr := store.CreateNode(ctx, &model.Node{StorageID: st.ID, Name: path.Base(p), Path: p,
			PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: model.NodeTypeFile, Size: 1})
		require.NoError(t, cerr)
		require.NoError(t, idx.IndexNode(ctx, n))
	}
	u, err := store.CreateUser(ctx, "icerik@rows.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	_, err = store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: "acik", IsDir: true, UserID: u.ID, Level: model.GrantViewer})
	require.NoError(t, err)
	ops := newAIOps(store, nil, nil, "")
	ops.acl = acl.New(store)

	refused := 0
	for n := 1; ; n++ {
		require.Less(t, n, 50)
		store.Break(func(m string, i int) bool { return m == "ListFileGrantsByStorageUser" && i == n })
		entries, err := mcpSearch(auth.WithUser(ctx, u), ops, idx, "proj://acik", "rapor", true, url.Values{})
		for _, e := range entries {
			assert.NotEqual(t, "rapor-hidden.txt", e.Name, "lookup %d was not answered", n)
		}
		if store.Asked("ListFileGrantsByStorageUser") < n {
			require.NoError(t, err)
			require.Len(t, entries, 1)
			break
		}
		if err != nil {
			refused++
		}
	}
	assert.Greater(t, refused, 1, "both halves of the search ask")
}
