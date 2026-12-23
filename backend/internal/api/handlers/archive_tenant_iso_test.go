package handlers_test

// The archive routes across the tenant boundary. They take the storage as a
// bare `storage_id` in the body, and the ACL is tenant-blind: it answers
// "owner" for an administrator and "editor" for a member of a storage without
// RBAC, whichever tenant the storage belongs to.

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/ops"
)

func zipBytes(t *testing.T, members map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range members {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(w, content)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.String()
}

// diskOf is every file under root with its content: what a refused request
// must leave exactly as it was.
func diskOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	}))
	return out
}

func (f *mtFix) setRBAC(t *testing.T, id int64, on bool) {
	t.Helper()
	st, err := f.Store.GetStorage(context.Background(), id)
	require.NoError(t, err)
	st.RBACEnabled = on
	require.NoError(t, f.Store.UpdateStorage(context.Background(), st))
}

func (f *mtFix) opCount(t *testing.T) int {
	t.Helper()
	list, err := f.Ops.List(context.Background(), "")
	require.NoError(t, err)
	return len(list)
}

// archiveCalls are the archive routes that take a storage_id, each asked for
// the storage named by id.
func archiveCalls(id int64) map[string]map[string]any {
	return map[string]map[string]any{
		"list":          {"storage_id": id, "path": "gizli.zip"},
		"extract":       {"storage_id": id, "path": "gizli.zip", "dest": "cikan"},
		"extract-plain": {"storage_id": id, "path": "gizli.zip"},
		"add":           {"storage_id": id, "path": "yeni.zip", "files": []map[string]any{{"name": "a.txt", "source": "gizli.txt"}}},
		"add-existing":  {"storage_id": id, "path": "gizli.zip", "files": []map[string]any{{"name": "a.txt", "source": "gizli.txt"}}},
		"create":        {"storage_id": id, "dest": "paket.zip", "format": "zip", "sources": []string{"alpha://kendi.txt"}},
	}
}

func archiveRoute(name string) string {
	switch name {
	case "extract-plain":
		name = "extract"
	case "add-existing":
		name = "add"
	}
	return "/api/files/archive/" + name
}

func TestArchive_AnotherTenantsStorageIsNotThere(t *testing.T) {
	for _, rbac := range []bool{false, true} {
		t.Run(fmt.Sprintf("rbac=%v", rbac), func(t *testing.T) {
			f := newMTFix(t, true)
			f.seedFile(t, f.StA, f.RootA, "kendi.txt", "alpha's own file")
			f.seedFile(t, f.StB, f.RootB, "gizli.txt", "bravo's private file")
			f.seedFile(t, f.StB, f.RootB, "gizli.zip", zipBytes(t, map[string]string{"maas.txt": "bravo"}))
			f.setRBAC(t, f.StB.ID, rbac)
			before := diskOf(t, f.RootB)

			for who, c := range map[string]*http.Client{"member": f.A, "admin": f.AdminA} {
				missing := archiveCalls(987654)
				for name, body := range archiveCalls(f.StB.ID) {
					t.Run(who+"/"+name, func(t *testing.T) {
						ops0 := f.opCount(t)
						status, got := doJSON(t, c, http.MethodPost, f.URL+archiveRoute(name), body)
						assert.Equal(t, http.StatusNotFound, status, "%v", got)
						assert.Equal(t, ops0, f.opCount(t), "nothing may be queued")
						// A storage that does not exist gets the same answer, byte for byte.
						status2, got2 := doJSON(t, c, http.MethodPost, f.URL+archiveRoute(name), missing[name])
						assert.Equal(t, status, status2)
						assert.Equal(t, got, got2)
					})
				}
			}
			f.drainOps(t)
			assert.Equal(t, before, diskOf(t, f.RootB), "the other tenant's storage must be untouched")
		})
	}
}

// Controls: the same requests on the caller's own storage, by the platform
// operator, and on an install without tenants are answered as before.
func TestArchive_TheTenantCheckLeavesTheRestAlone(t *testing.T) {
	run := func(t *testing.T, f *mtFix, c *http.Client) {
		f.seedFile(t, f.StA, f.RootA, "kendi.txt", "alpha's own file")
		f.seedFile(t, f.StB, f.RootB, "gizli.txt", "bravo's file")
		f.seedFile(t, f.StB, f.RootB, "gizli.zip", zipBytes(t, map[string]string{"maas.txt": "bravo"}))
		calls := archiveCalls(f.StB.ID)
		status, got := doJSON(t, c, http.MethodPost, f.URL+archiveRoute("list"), calls["list"])
		require.Equal(t, http.StatusOK, status, "%v", got)
		status, got = doJSON(t, c, http.MethodPost, f.URL+archiveRoute("extract"), calls["extract"])
		require.Equal(t, http.StatusAccepted, status, "%v", got)
		status, got = doJSON(t, c, http.MethodPost, f.URL+archiveRoute("add"), calls["add"])
		require.Equal(t, http.StatusOK, status, "%v", got)
		f.drainOps(t)
		list, err := f.Ops.List(context.Background(), "")
		require.NoError(t, err)
		for _, op := range list {
			assert.Equal(t, ops.StatusOK, op.Status, op.Error)
		}
		disk := diskOf(t, f.RootB)
		assert.Equal(t, "bravo", disk["cikan/maas.txt"])
		assert.Contains(t, disk, "yeni.zip")
	}
	t.Run("own storage", func(t *testing.T) { f := newMTFix(t, true); run(t, f, f.B) })
	t.Run("supertenant", func(t *testing.T) { f := newMTFix(t, true); run(t, f, f.Super) })
	t.Run("single tenant", func(t *testing.T) { f := newMTFix(t, false); run(t, f, f.A) })
}

// A pack job waiting in the queue asks again whose its SOURCES are: the queue's
// own guard (ops.SetTenantGuard) knows only the storage the archive is written
// to, and a source can lie on another one.
func TestArchive_AQueuedPackLeavesOutAStorageThatHasLeftTheTenant(t *testing.T) {
	f := newMTFix(t, true)
	f.seedFile(t, f.StA, f.RootA, "kendi.txt", "alpha's own file")
	f.seedFile(t, f.StA2, f.RootA2, "tasinan.txt", "on the storage that moves")
	pack := func(dest string) {
		status, got := doJSON(t, f.A, http.MethodPost, f.URL+archiveRoute("create"), map[string]any{
			"dest": "alpha://" + dest, "format": "zip", "sources": []string{"alpha://kendi.txt", "alpha-arsiv://tasinan.txt"},
		})
		require.Equal(t, http.StatusAccepted, status, "%v", got)
	}
	members := func(name string) []string {
		zr, err := zip.OpenReader(filepath.Join(f.RootA, name))
		require.NoError(t, err)
		defer zr.Close()
		var out []string
		for _, m := range zr.File {
			out = append(out, m.Name)
		}
		return out
	}

	pack("once.zip")
	f.drainOps(t)
	assert.ElementsMatch(t, []string{"kendi.txt", "tasinan.txt"}, members("once.zip"))

	pack("sonra.zip")
	f.moveStorage(t, f.StA2.ID, f.ProvA, f.ProvB)
	f.drainOps(t)
	assert.Equal(t, []string{"kendi.txt"}, members("sonra.zip"))
}

// A key confined to a folder names its storage. Another tenant's name is
// answered as a name nobody has.
func TestSelfToken_AnotherTenantsStorageNameIsUnknown(t *testing.T) {
	f := newMTFix(t, true)
	mint := func(storage string) (int, map[string]any) {
		return doJSON(t, f.A, http.MethodPost, f.URL+"/api/tokens", map[string]any{
			"label": "k", "scopes": "read,root:" + storage + "://",
		})
	}
	status, foreign := mint("bravo")
	missing, unknown := mint("yok-boyle-depo")
	assert.Equal(t, http.StatusForbidden, status, "%v", foreign)
	assert.Equal(t, missing, status)
	assert.Equal(t, unknown, foreign)
	status, own := mint("alpha")
	assert.Less(t, status, 300, "%v", own)
}
