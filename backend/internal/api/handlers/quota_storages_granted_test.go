package handlers_test

// GET /api/files/quota/storages for a person who holds folders, not drives
// (GitHub #149): the figure is what they can OPEN of the drive.
//
// RED PROOF (0.63.0): somebody granted one folder on an RBAC storage was told
// the whole storage's size ("Cloud: 54.9 GB used" on Home's card and in the
// navigation panel's storage line), a figure about folders they were never
// shown. Every test below that names a subtotal fails there with the drive's
// total.
//
// ⚠ These tests call the handler with an httptest.ResponseRecorder and the
// person on the context, on purpose: no socket, so they run on a Windows
// machine whose firewall drops a test binary's loopback connections
// (testutil.NewTestServer). quota_storages_test.go holds the same rule through
// the real router.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// grantedUsageFix is the endpoint over an in-memory store, with the RBAC
// resolver the router wires.
type grantedUsageFix struct {
	t     *testing.T
	ctx   context.Context
	store db.Store
	h     *handlers.Quota
}

func newGrantedUsageFix(t *testing.T) *grantedUsageFix {
	t.Helper()
	_, store := testutil.NewTestDB(t)
	h := handlers.NewQuota(nil, store)
	h.AttachACL(acl.New(store))
	return &grantedUsageFix{t: t, ctx: context.Background(), store: store, h: h}
}

func (f *grantedUsageFix) storage(name string, rbac bool) *model.Storage {
	f.t.Helper()
	st, err := f.store.CreateStorage(f.ctx, &model.Storage{
		Name: name, Driver: "local", MountPath: "/data/" + name, ConfigJSON: json.RawMessage(`{"root":"/data/` + name + `"}`),
		SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true, RBACEnabled: rbac,
	})
	require.NoError(f.t, err)
	return st
}

func (f *grantedUsageFix) node(st *model.Storage, p string, typ model.NodeType, size int64) *model.Node {
	f.t.Helper()
	n, err := f.store.CreateNode(f.ctx, &model.Node{
		StorageID: st.ID, Name: path.Base(p), Path: p, PathHash: pathkey.Hash(st.ID, p),
		StorageKey: p, Type: typ, Size: size,
	})
	require.NoError(f.t, err, "seed %s", p)
	return n
}

func (f *grantedUsageFix) file(st *model.Storage, p string, size int64) *model.Node {
	f.t.Helper()
	return f.node(st, p, model.NodeTypeFile, size)
}

func (f *grantedUsageFix) user(email, role string) *model.User {
	f.t.Helper()
	u, err := f.store.CreateUser(f.ctx, email, "x", role, "en", "UTC")
	require.NoError(f.t, err)
	return u
}

func (f *grantedUsageFix) grant(st *model.Storage, u *model.User, prefix, level string, isDir bool) *model.FileGrant {
	f.t.Helper()
	g, err := f.store.CreateFileGrant(f.ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: prefix, IsDir: isDir, UserID: u.ID, Level: level})
	require.NoError(f.t, err)
	return g
}

// grantedRow is one drive of the answer, coverage included.
type grantedRow struct {
	Name      string `json:"name"`
	UsedBytes int64  `json:"used_bytes"`
	FileCount int64  `json:"file_count"`
	Coverage  *struct {
		Complete bool   `json:"complete"`
		Reason   string `json:"reason"`
	} `json:"coverage"`
}

// usage asks the endpoint as u and returns its rows by drive name.
func (f *grantedUsageFix) usage(u *model.User) map[string]grantedRow {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/files/quota/storages", nil)
	req = req.WithContext(auth.WithUser(req.Context(), u))
	rec := httptest.NewRecorder()
	f.h.StorageUsage(rec, req)
	require.Equal(f.t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	var body struct {
		Storages []grantedRow `json:"storages"`
	}
	require.NoError(f.t, json.Unmarshal(rec.Body.Bytes(), &body), "body: %s", rec.Body.String())
	out := map[string]grantedRow{}
	for _, r := range body.Storages {
		out[r.Name] = r
	}
	return out
}

// seedCloud is a drive with a folder somebody is granted, what is beside it
// and what only looks like part of it: 1500 bytes in two files under /alfa,
// 57,007 more around it.
func (f *grantedUsageFix) seedCloud() *model.Storage {
	cloud := f.storage("cloud", true)
	f.node(cloud, "/alfa", model.NodeTypeDirectory, 1500) // the folder's cached recursive size
	f.file(cloud, "/alfa/doc.txt", 1200)
	f.node(cloud, "/alfa/sub", model.NodeTypeDirectory, 300)
	f.file(cloud, "/alfa/sub/deep.txt", 300)
	trashed := f.file(cloud, "/alfa/old.txt", 999)
	require.NoError(f.t, f.store.SoftDeleteNode(f.ctx, trashed.ID))
	f.file(cloud, "/alfa-eski/x.txt", 7)
	f.file(cloud, "/beta/secret.bin", 50000)
	f.file(cloud, "/gamma/one.txt", 6000)
	f.file(cloud, "/gamma/two.txt", 1000)
	return cloud
}

const cloudTotal, cloudFiles = int64(1200 + 300 + 7 + 50000 + 6000 + 1000), int64(6)

// A person granted one folder is told the size of that folder: its live
// files at any depth, not the folder row's cached size on top, not a trashed
// file, not a sibling that only starts with its name, and nothing of the
// folders beside it.
func TestStorageUsage_AFolderGrantCountsOnlyThatFolder(t *testing.T) {
	f := newGrantedUsageFix(t)
	cloud := f.seedCloud()
	u := f.user("alfa@usage.test", model.RoleUser)
	f.grant(cloud, u, "alfa", model.GrantViewer, true)

	row, ok := f.usage(u)["cloud"]
	require.True(t, ok, "the drive the person holds a folder of is reported")
	assert.Equal(t, int64(1500), row.UsedBytes, "the granted folder's files, and nothing else of the drive")
	assert.Equal(t, int64(2), row.FileCount)
}

// Grants that reach one place more than once - a folder and a folder inside
// it, a person's grant and their group's on the same folder - count it once;
// a file granted alone counts that file.
func TestStorageUsage_NestedGrantsAreCountedOnce(t *testing.T) {
	f := newGrantedUsageFix(t)
	cloud := f.seedCloud()
	u := f.user("nested@usage.test", model.RoleUser)
	f.grant(cloud, u, "alfa", model.GrantViewer, true)
	f.grant(cloud, u, "alfa/sub", model.GrantEditor, true)
	f.grant(cloud, u, "alfa/doc.txt", model.GrantOwner, false)
	f.grant(cloud, u, "gamma/one.txt", model.GrantViewer, false)

	group, err := f.store.CreateGroup(f.ctx, &model.Group{Name: "Okurlar"})
	require.NoError(t, err)
	require.NoError(t, f.store.AddGroupMember(f.ctx, group.ID, u.ID))
	for _, p := range []string{"alfa", "alfa/sub"} {
		_, err := f.store.CreateGroupFileGrant(f.ctx, &model.FileGrant{StorageID: cloud.ID, PathPrefix: p, IsDir: true, GroupID: group.ID, Level: model.GrantViewer})
		require.NoError(t, err)
	}

	row := f.usage(u)["cloud"]
	assert.Equal(t, int64(1500+6000), row.UsedBytes, "alfa once, and the one file of gamma")
	assert.Equal(t, int64(3), row.FileCount)

	// A viewer account holding an editor grant reads there, so it counts.
	viewer := f.user("viewer@usage.test", model.RoleViewer)
	f.grant(cloud, viewer, "gamma", model.GrantEditor, true)
	row = f.usage(viewer)["cloud"]
	assert.Equal(t, int64(7000), row.UsedBytes)
	assert.Equal(t, int64(2), row.FileCount)
}

// Whoever can open the drive's root gets the drive: an administrator, a
// person granted the root, anybody on a drive with RBAC off. And the drive's
// total, cached for them, is never what a folder holder is served.
func TestStorageUsage_TheRootAndAdministratorsGetTheDrive(t *testing.T) {
	f := newGrantedUsageFix(t)
	cloud := f.seedCloud()
	open := f.storage("open", false)
	f.file(open, "/a/x.bin", 4242)

	admin := f.user("admin@usage.test", model.RoleAdmin)
	rooted := f.user("root@usage.test", model.RoleUser)
	f.grant(cloud, rooted, "", model.GrantViewer, true)
	alfa := f.user("alfa@usage.test", model.RoleUser)
	f.grant(cloud, alfa, "alfa", model.GrantViewer, true)

	// The administrator asks first, so the drive's total is in the cache
	// when the folder holder asks.
	rows := f.usage(admin)
	assert.Equal(t, cloudTotal, rows["cloud"].UsedBytes, "the administrator: the drive")
	assert.Equal(t, cloudFiles, rows["cloud"].FileCount)
	assert.Equal(t, int64(4242), rows["open"].UsedBytes)
	assert.Equal(t, int64(1500), f.usage(alfa)["cloud"].UsedBytes, "the folder holder, right after: their folder, not the cached total")

	rows = f.usage(rooted)
	assert.Equal(t, cloudTotal, rows["cloud"].UsedBytes, "a grant on the root is the drive")
	assert.Equal(t, cloudFiles, rows["cloud"].FileCount)
	assert.Equal(t, int64(4242), rows["open"].UsedBytes, "RBAC off: everybody's, whole")
	assert.Equal(t, int64(4242), f.usage(alfa)["open"].UsedBytes)
}

// A drive the person can open nothing of is not listed at all: not its name,
// not a 0 (unchanged by #149).
func TestStorageUsage_ADriveYouCannotOpenIsNotListed(t *testing.T) {
	f := newGrantedUsageFix(t)
	cloud := f.seedCloud()
	closed := f.storage("closed", true)
	f.file(closed, "/gizli/plan.txt", 999000)
	u := f.user("alfa@usage.test", model.RoleUser)
	f.grant(cloud, u, "alfa", model.GrantViewer, true)

	rows := f.usage(u)
	_, listed := rows["closed"]
	assert.False(t, listed, "a drive with no grant of theirs: %v", rows)
	_, listed = rows["cloud"]
	assert.True(t, listed)
}

// What is cached is each granted part's figure, never a person's sum: a grant
// given or taken away shows at the next load, not after the cache ages.
func TestStorageUsage_AGrantChangeIsNotServedFromTheCache(t *testing.T) {
	f := newGrantedUsageFix(t)
	cloud := f.seedCloud()
	u := f.user("alfa@usage.test", model.RoleUser)
	f.grant(cloud, u, "alfa", model.GrantViewer, true)
	require.Equal(t, int64(1500), f.usage(u)["cloud"].UsedBytes)

	beta := f.grant(cloud, u, "beta", model.GrantViewer, true)
	assert.Equal(t, int64(1500+50000), f.usage(u)["cloud"].UsedBytes, "the new folder counts at once")

	require.NoError(t, f.store.DeleteFileGrant(f.ctx, beta.ID))
	assert.Equal(t, int64(1500), f.usage(u)["cloud"].UsedBytes, "and stops counting at once")
}

// grantedLazy is a lazily catalogued drive that is not all catalogued yet:
// partial names the folders whose size leaves something out.
type grantedLazy struct {
	cov     *syncpkg.CatalogueCoverage
	partial map[string]bool
}

func (l *grantedLazy) CatalogueOpened(int64, string)               {}
func (l *grantedLazy) CatalogueCurrent(int64, string) (bool, bool) { return true, false }
func (l *grantedLazy) CatalogueBehind(int64, string) bool          { return false }
func (l *grantedLazy) CatalogueCoverage(context.Context, *model.Storage) *syncpkg.CatalogueCoverage {
	return l.cov
}
func (l *grantedLazy) CatalogueSizePartial(_ context.Context, _ int64, dirs []string) map[string]bool {
	out := map[string]bool{}
	for _, d := range dirs {
		out[d] = l.partial[d]
	}
	return out
}
func (l *grantedLazy) CatalogueSubtree(int64, string) {}
func (l *grantedLazy) NoteActivity(int64)             {}

// On a drive whose catalogue does not cover all of it, a person's figure is a
// lower bound only when THEIR part is not covered: the drive filling
// elsewhere does not make their exact figure "at least".
func TestStorageUsage_CoverageIsAboutTheGrantedPart(t *testing.T) {
	f := newGrantedUsageFix(t)
	cloud := f.seedCloud()
	lazy := &grantedLazy{
		cov:     &syncpkg.CatalogueCoverage{Complete: false, Reason: syncpkg.CoverageFilling, Mode: string(model.SyncModeLazy)},
		partial: map[string]bool{"/alfa": false, "/beta": true, "/": true},
	}
	f.h.AttachLazy(lazy)

	alfa := f.user("alfa@usage.test", model.RoleUser)
	f.grant(cloud, alfa, "alfa", model.GrantViewer, true)
	beta := f.user("beta@usage.test", model.RoleUser)
	f.grant(cloud, beta, "beta", model.GrantViewer, true)
	both := f.user("both@usage.test", model.RoleUser)
	f.grant(cloud, both, "alfa", model.GrantViewer, true)
	f.grant(cloud, both, "beta", model.GrantViewer, true)
	doc := f.user("doc@usage.test", model.RoleUser)
	f.grant(cloud, doc, "alfa/doc.txt", model.GrantViewer, false)
	admin := f.user("admin@usage.test", model.RoleAdmin)

	assert.Nil(t, f.usage(alfa)["cloud"].Coverage, "alfa is catalogued in full: the figure is exact")
	assert.Nil(t, f.usage(doc)["cloud"].Coverage, "a file is as complete as the folder it is in")
	require.NotNil(t, f.usage(beta)["cloud"].Coverage, "beta is not: a lower bound")
	assert.Equal(t, syncpkg.CoverageFilling, f.usage(beta)["cloud"].Coverage.Reason)
	assert.NotNil(t, f.usage(both)["cloud"].Coverage, "one part of theirs is not covered: a lower bound")
	assert.NotNil(t, f.usage(admin)["cloud"].Coverage, "the drive's total is a lower bound while the drive fills")

	// While the drive's first scan runs, nothing of it is covered.
	lazy.cov = &syncpkg.CatalogueCoverage{Complete: false, Reason: syncpkg.CoverageFirstScan}
	require.NotNil(t, f.usage(alfa)["cloud"].Coverage)
	assert.Equal(t, syncpkg.CoverageFirstScan, f.usage(alfa)["cloud"].Coverage.Reason)

	// And a drive catalogued in full is exact for everybody.
	lazy.cov = nil
	assert.Nil(t, f.usage(beta)["cloud"].Coverage)
	assert.Nil(t, f.usage(admin)["cloud"].Coverage)
}
