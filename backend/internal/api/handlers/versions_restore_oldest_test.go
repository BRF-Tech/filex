package handlers_test

// Restoring a version of a file whose history is full. The restore keeps the
// content it replaces as a version, and with the history at its limit that
// pushed out the oldest version - the one being restored, when it is the
// oldest. The answer was a 500 and the version was gone for good. With one
// version kept (versions.keep_n = 1) every restore was that restore.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// fillHistory adds versions with bytes of their own until the file has total.
func (f *vzFixture) fillHistory(t *testing.T, total int) {
	t.Helper()
	dbtest.NoProtection(t, f.store)
	ctx := context.Background()
	dir := filepath.Join(f.root, ".versions", strconv.FormatInt(f.node.ID, 10))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for n := f.versionCount(t) + 1; n <= total; n++ {
		body := fmt.Sprintf("content of version %d", n)
		require.NoError(t, os.WriteFile(filepath.Join(dir, strconv.Itoa(n)), []byte(body), 0o644))
		_, err := f.store.CreateNodeVersion(ctx, &model.NodeVersion{
			NodeID: f.node.ID, VersionN: n, Size: int64(len(body)),
			StorageKey: fmt.Sprintf(".versions/%d/%d", f.node.ID, n),
		})
		require.NoError(t, err)
	}
}

func (f *vzFixture) keepN(t *testing.T, n int) {
	t.Helper()
	dbtest.NoProtection(t, f.store)
	require.NoError(t, f.store.UpsertSetting(context.Background(), versioning.SettingKeyKeepN, strconv.Itoa(n)))
}

func (f *vzFixture) versions(t *testing.T) []*model.NodeVersion {
	t.Helper()
	rows, err := f.store.ListNodeVersions(context.Background(), f.node.ID)
	require.NoError(t, err)
	return rows
}

func (f *vzFixture) versionBytes(t *testing.T, v *model.NodeVersion) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(v.StorageKey)))
	require.NoError(t, err)
	return string(b)
}

func (f *vzFixture) restore(t *testing.T, c *http.Client, version int64, keep bool) (int, map[string]any) {
	t.Helper()
	return doJSON(t, c, http.MethodPost, f.srv.URL+"/api/files/versions/restore",
		map[string]any{"node_id": f.node.ID, "version_id": version, "snapshot_current": keep})
}

func TestVersionRestore_TheOldestOfAFullHistory(t *testing.T) {
	for _, guard := range []bool{true, false} {
		t.Run(fmt.Sprintf("guard %v", guard), func(t *testing.T) {
			f := newVZFixture(t)
			t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })
			if !guard {
				writehook.ConfigureOverwriteGuard(nil)
			}
			user := f.asRole(t, model.RoleUser, "editor@test.local")
			f.fillHistory(t, versioning.DefaultRetention)

			status, body := f.restore(t, user, f.version, true)
			require.Equal(t, http.StatusOK, status, "%v", body)
			assert.Equal(t, vzOld, f.liveBytes(t))
			rows := f.versions(t)
			assert.Len(t, rows, versioning.DefaultRetention, "the limit does not hold after a restore")
			assert.Equal(t, vzLive, f.versionBytes(t, rows[0]), "what the restore replaced is not in the history")
		})
	}
}

func TestVersionRestore_WithOneVersionKept(t *testing.T) {
	f := newVZFixture(t)
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	f.keepN(t, 1)

	status, body := f.restore(t, user, f.version, false)
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, vzOld, f.liveBytes(t))
	rows := f.versions(t)
	require.Len(t, rows, 1)
	assert.Equal(t, vzLive, f.versionBytes(t, rows[0]))

	// And back.
	status, body = f.restore(t, user, rows[0].ID, false)
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, vzLive, f.liveBytes(t))
	rows = f.versions(t)
	require.Len(t, rows, 1)
	assert.Equal(t, vzOld, f.versionBytes(t, rows[0]))
}

// The case a person meets: the file was emptied by mistake, and the one
// version kept is its content.
func TestVersionRestore_AnEmptiedFileWithOneVersionKept(t *testing.T) {
	f := newVZFixture(t)
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	f.keepN(t, 1)
	status, body := doJSON(t, user, http.MethodPost, f.srv.URL+"/api/files/save-text",
		map[string]any{"path": "main://contract.txt", "content": ""})
	require.Equal(t, http.StatusOK, status, "%v", body)
	rows := f.versions(t)
	require.Len(t, rows, 1)
	require.Equal(t, vzLive, f.versionBytes(t, rows[0]))

	status, body = f.restore(t, user, rows[0].ID, true)
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Equal(t, vzLive, f.liveBytes(t))
	assert.Len(t, f.versions(t), 1)
}

// A version that is not this file's changes nothing: no content, no version
// taken, none pushed out.
func TestVersionRestore_AVersionThatIsNotTheFilesChangesNothing(t *testing.T) {
	f := newVZFixture(t)
	ctx := context.Background()
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	f.fillHistory(t, versioning.DefaultRetention)

	other, err := f.store.CreateNode(ctx, &model.Node{
		StorageID: f.storage.ID, Name: "other.txt", Path: "other.txt", Type: model.NodeTypeFile,
		PathHash: mutTestPathHash(f.storage.ID, "other.txt"),
	})
	require.NoError(t, err)
	foreign, err := f.store.CreateNodeVersion(ctx, &model.NodeVersion{NodeID: other.ID, VersionN: 1, StorageKey: ".versions/contract.txt.v1"})
	require.NoError(t, err)
	// One whose bytes are gone from the storage.
	lost := f.versions(t)[3]
	require.NoError(t, os.Remove(filepath.Join(f.root, filepath.FromSlash(lost.StorageKey))))

	before := f.versions(t)
	for name, id := range map[string]int64{"unknown": 999999, "another file's": foreign.ID, "its bytes are gone": lost.ID} {
		status, body := f.restore(t, user, id, true)
		assert.Equal(t, http.StatusNotFound, status, "%s: %v", name, body)
		assert.Equal(t, vzLive, f.liveBytes(t), name)
		assert.Equal(t, before, f.versions(t), name)
	}
}

// Two people restore two versions at once. Each gets the version or the
// answer that it is gone, never a failure half-way.
func TestVersionRestore_TwoAtOnce(t *testing.T) {
	f := newVZFixture(t)
	user := f.asRole(t, model.RoleUser, "editor@test.local")
	f.fillHistory(t, versioning.DefaultRetention)
	rows := f.versions(t)
	a, b := rows[len(rows)-1], rows[len(rows)-2]
	contents := map[int64]string{a.ID: f.versionBytes(t, a), b.ID: f.versionBytes(t, b)}

	type answer struct {
		id     int64
		status int
	}
	answers := make(chan answer, 2)
	for _, id := range []int64{a.ID, b.ID} {
		go func() {
			status, _ := f.restore(t, user, id, false)
			answers <- answer{id, status}
		}()
	}
	restored := []string{}
	for range 2 {
		got := <-answers
		if got.status == http.StatusOK {
			restored = append(restored, contents[got.id])
			continue
		}
		assert.Equal(t, http.StatusNotFound, got.status)
	}
	require.NotEmpty(t, restored)
	assert.Contains(t, restored, f.liveBytes(t))
	rows = f.versions(t)
	assert.Len(t, rows, versioning.DefaultRetention)
	for _, v := range rows {
		assert.NotEmpty(t, f.versionBytes(t, v))
	}
}
