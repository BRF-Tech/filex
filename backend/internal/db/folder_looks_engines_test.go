package db_test

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// TestFolderLooksOnEveryEngine pins migration 00144 and db.FolderLookSQL
// (GitHub #157, task #424): a folder carries the team's appearance and each
// person's own side by side, read for many folders in one call; it follows
// a rename and a move inside the storage (the row's id is kept); it goes
// with the folder when the folder is purged and with the person when the
// account is deleted; an uploaded icon is one row per tenant and content,
// and one nobody names is let go.
func TestFolderLooksOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			st := createEngineStorage(t, store)
			ada, err := store.CreateUser(ctx, "ada@example.test", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			bob, err := store.CreateUser(ctx, "bob@example.test", "x", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			folder := func(p string) *model.Node {
				n, err := store.CreateNode(ctx, &model.Node{
					StorageID: st.ID, Name: lastSegment(p), Path: p,
					PathHash: pathkey.Hash(st.ID, p), StorageKey: p, Type: model.NodeTypeDirectory,
				})
				require.NoError(t, err, p)
				return n
			}
			projects, archive, gone := folder("/Projects"), folder("/Archive"), folder("/Gone")

			put := func(n *model.Node, tenant, owner int64, color, icon, sha string) string {
				prev, err := store.PutFolderLook(ctx, model.FolderLookRow{
					NodeID: n.ID, TenantID: tenant, OwnerID: owner, Color: color, Icon: icon, IconSHA: sha,
					App: "folder-colors", SetBy: ada.ID, UpdatedAt: 1_765_000_000,
				})
				require.NoError(t, err)
				return prev
			}
			put(projects, 0, 0, "#3b82f6", "star", "")
			put(projects, 0, ada.ID, "#ef4444", "", "")
			put(projects, 4, 0, "#22c55e", "", "")
			put(archive, 0, bob.ID, "#000000", "", "")
			put(gone, 0, 0, "#ffffff", "", "")
			// Written again: one row, the new values (no second row in the key).
			put(projects, 0, 0, "#3b82f6", "heart", "")

			got := func(ids []int64, owner int64, tenants []int64) []string {
				rows, err := store.FolderLooksOf(ctx, ids, owner, tenants)
				require.NoError(t, err)
				var out []string
				for _, r := range rows {
					require.Equal(t, st.ID, r.StorageID, "the folder's storage comes with the row")
					out = append(out, lastSegmentOf(store, ctx, t, r.NodeID)+" t"+itoa(r.TenantID)+" o"+ownerName(r.OwnerID, ada.ID, bob.ID)+" "+r.Color+" "+r.Icon)
				}
				sort.Strings(out)
				return out
			}
			all := []int64{projects.ID, archive.ID, gone.ID}
			// Ada: the team's rows of every tenant and her own; never Bob's.
			require.Equal(t, []string{
				"Gone t0 oteam #ffffff ",
				"Projects t0 oada #ef4444 ",
				"Projects t0 oteam #3b82f6 heart",
				"Projects t4 oteam #22c55e ",
			}, got(all, ada.ID, nil))
			// Confined to tenant 4 (and 0): the same, nothing else of tenant 4's.
			require.Equal(t, []string{
				"Gone t0 oteam #ffffff ",
				"Projects t0 oada #ef4444 ",
				"Projects t0 oteam #3b82f6 heart",
				"Projects t4 oteam #22c55e ",
			}, got(all, ada.ID, []int64{4, 0}))
			require.Equal(t, []string{"Projects t4 oteam #22c55e "}, got(all, 0, []int64{4}))
			// Nobody: the team's only.
			require.Len(t, got(all, 0, nil), 3)
			// An empty tenant list is no tenant at all.
			require.Empty(t, got(all, ada.ID, []int64{}))

			// A rename and a move inside the storage keep the row's id, so
			// the appearance follows.
			require.NoError(t, store.MoveNode(ctx, projects.ID, &archive.ID, "Projects 2026", "/Archive/Projects 2026", pathkey.Hash(st.ID, "/Archive/Projects 2026")))
			require.Contains(t, got([]int64{projects.ID}, ada.ID, nil), "Projects 2026 t0 oada #ef4444 ")

			// Purging the folder takes its appearances with it.
			require.NoError(t, store.HardDeleteNode(ctx, gone.ID))
			require.Empty(t, got([]int64{gone.ID}, 0, nil))
			// Deleting an account takes its own appearances with it.
			require.NoError(t, store.DeleteUser(ctx, bob.ID))
			require.Empty(t, got([]int64{archive.ID}, bob.ID, nil))

			// Uploaded icons: one row per tenant and content.
			sha := strings.Repeat("ab", 32)
			svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M0 0h1"/></svg>`)
			require.NoError(t, store.PutFolderLookIcon(ctx, 4, sha, svg, 100))
			require.NoError(t, store.PutFolderLookIcon(ctx, 4, sha, svg, 200), "the same bytes again change nothing")
			b, ok, err := store.FolderLookIcon(ctx, 4, sha)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, svg, b)
			_, ok, err = store.FolderLookIcon(ctx, 0, sha)
			require.NoError(t, err)
			require.False(t, ok, "an icon is its tenant's")

			// Named by a row, it stays; let go, it goes.
			require.Equal(t, "", put(projects, 4, 0, "", "svg:"+sha, sha))
			dropped, err := store.DropFolderLookIcon(ctx, 4, sha)
			require.NoError(t, err)
			require.False(t, dropped, "an icon in use stays")
			prev, err := store.DeleteFolderLook(ctx, projects.ID, 4, 0)
			require.NoError(t, err)
			require.Equal(t, sha, prev, "the delete names the icon the row carried")
			dropped, err = store.DropFolderLookIcon(ctx, 4, sha)
			require.NoError(t, err)
			require.True(t, dropped)

			// The sweep: unnamed and older than the cut, gone; newer, kept.
			old, fresh := strings.Repeat("cd", 32), strings.Repeat("ef", 32)
			require.NoError(t, store.PutFolderLookIcon(ctx, 0, old, svg, 100))
			require.NoError(t, store.PutFolderLookIcon(ctx, 0, fresh, svg, 900))
			n, err := store.PruneFolderLookIcons(ctx, 500)
			require.NoError(t, err)
			require.Equal(t, int64(1), n)
			_, ok, _ = store.FolderLookIcon(ctx, 0, fresh)
			require.True(t, ok)
		})
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func ownerName(id, ada, bob int64) string {
	switch id {
	case 0:
		return "team"
	case ada:
		return "ada"
	case bob:
		return "bob"
	}
	return "?"
}

func lastSegmentOf(store interface {
	GetNode(context.Context, int64) (*model.Node, error)
}, ctx context.Context, t *testing.T, id int64) string {
	t.Helper()
	n, err := store.GetNode(ctx, id)
	require.NoError(t, err)
	return n.Name
}
