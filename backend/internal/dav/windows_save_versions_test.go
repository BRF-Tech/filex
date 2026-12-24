package dav

// GitHub #201, task #564: one save through Windows' WebDAV client is an empty
// PUT and then the PUT of the content, 110-140 ms apart in the report. filex
// kept what each PUT replaced, so every save left two versions, the content
// and the empty state in between, and half of the retention limit went to
// versions with nothing in them.
//
// The tests drive the whole sequence over HTTP: LOCK, the empty PUT and the
// PUT of the content under its token, the PROPPATCH of the file's times,
// UNLOCK.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

const lockBody = `<?xml version="1.0" encoding="utf-8"?>` +
	`<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope>` +
	`<D:locktype><D:write/></D:locktype><D:owner><D:href>PC\alice</D:href></D:owner></D:lockinfo>`

const timesBody = `<?xml version="1.0" encoding="utf-8"?>` +
	`<D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:schemas-microsoft-com:"><D:set><D:prop>` +
	`<Z:Win32LastModifiedTime>Tue, 22 Dec 2026 14:50:01 GMT</Z:Win32LastModifiedTime>` +
	`</D:prop></D:set></D:propertyupdate>`

// windowsSave is one save as Windows' client sends it. create: the file is
// made by an empty PUT before it is locked, as a new file is.
func (ha *harness) windowsSave(t *testing.T, rel, body string, create bool) {
	t.Helper()
	p := "/dav/depo/" + rel
	if create {
		ha.officePut(t, rel, "")
	}
	resp := ha.req(t, "LOCK", p, ha.adminEmail, ha.adminPass, lockBody, map[string]string{"Timeout": "Second-3600"})
	require.Contains(t, []int{http.StatusOK, http.StatusCreated}, resp.StatusCode)
	token := resp.Header.Get("Lock-Token")
	require.NotEmpty(t, token)
	held := map[string]string{"If": "(" + token + ")"}
	put := func(b string) {
		resp := ha.req(t, http.MethodPut, p, ha.adminEmail, ha.adminPass, b, held)
		require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, resp.StatusCode)
	}
	if !create {
		put("")
	}
	put(body)
	resp = ha.req(t, "PROPPATCH", p, ha.adminEmail, ha.adminPass, timesBody, held)
	require.Equal(t, http.StatusMultiStatus, resp.StatusCode)
	resp = ha.req(t, "UNLOCK", p, ha.adminEmail, ha.adminPass, "", map[string]string{"Lock-Token": token})
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
}

// versionBodies is what the versions of rel hold, oldest first.
func (ha *harness) versionBodies(t *testing.T, st *model.Storage, rel string) []string {
	t.Helper()
	ctx := context.Background()
	n := ha.nodeByPath(t, st.ID, rel)
	require.NotNil(t, n)
	vs, err := ha.store.ListNodeVersions(ctx, n.ID)
	require.NoError(t, err)
	drv, err := ha.resolver(st.ID)
	require.NoError(t, err)
	out := []string{}
	for i := len(vs) - 1; i >= 0; i-- {
		rc, err := drv.Read(ctx, vs[i].StorageKey)
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		require.NoError(t, err)
		assert.Equal(t, int64(len(b)), vs[i].Size, "a version's row says another size than its bytes")
		out = append(out, string(b))
	}
	return out
}

// The report's script: twenty saves of one new file. Every version is a
// content the file had, and all nineteen are there.
func TestWindowsSaves_KeepNoEmptyVersions(t *testing.T) {
	ha, st := versionedHarness(t)
	var want []string
	for i := 1; i <= 20; i++ {
		body := fmt.Sprintf("VERSION-%04d\r\n", i)
		ha.windowsSave(t, "test.txt", body, i == 1)
		if i < 20 {
			want = append(want, body)
		}
	}
	assert.Equal(t, want, ha.versionBodies(t, st, "test.txt"))
	assert.Equal(t, "VERSION-0020\r\n", ha.officeGet(t, "test.txt"))
}

// A new file made by the LOCK itself (a LOCK on a free name makes an empty
// file) and then written.
func TestWindowsSaves_AFileMadeByItsLockHasNoEmptyFirstVersion(t *testing.T) {
	ha, st := versionedHarness(t)
	p := "/dav/depo/new.docx"
	resp := ha.req(t, "LOCK", p, ha.adminEmail, ha.adminPass, lockBody, nil)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	held := map[string]string{"If": "(" + resp.Header.Get("Lock-Token") + ")"}
	resp = ha.req(t, http.MethodPut, p, ha.adminEmail, ha.adminPass, "first", held)
	require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, resp.StatusCode)
	assert.Empty(t, ha.versionBodies(t, st, "new.docx"))
}

// With one version kept, the empty state used to push out the only content
// the history had.
func TestWindowsSaves_WithOneVersionKeptItIsTheContent(t *testing.T) {
	ha, st := versionedHarness(t)
	require.NoError(t, ha.store.UpsertSetting(context.Background(), versioning.SettingKeyKeepN, "1"))
	ha.windowsSave(t, "a.txt", "one", true)
	ha.windowsSave(t, "a.txt", "two", false)
	assert.Equal(t, []string{"one"}, ha.versionBodies(t, st, "a.txt"))
}

// Office's first save of a new document: the name is taken by an empty file,
// the document is written beside it and put in its place.
func TestOfficeFirstSave_ThePlaceholderIsNoVersion(t *testing.T) {
	ha, st := versionedHarness(t)
	ha.officePut(t, "plan.docx", "")
	ha.officePut(t, "~WRD0001.tmp", "the document")
	ha.officeMove(t, "plan.docx", "~WRL0002.tmp", false)
	ha.officeMove(t, "~WRD0001.tmp", "plan.docx", false)
	ha.officeDel(t, "~WRL0002.tmp")

	assert.Equal(t, "the document", ha.officeGet(t, "plan.docx"))
	assert.Empty(t, ha.versionBodies(t, st, "plan.docx"))
	_, total, err := ha.store.ListTrashed(context.Background(), &st.ID, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 0, total)
}

// Two people: one's empty state is not the start of the other's save, and
// what either wrote is kept.
func TestWindowsSaves_AnotherPersonsEmptyStateIsKept(t *testing.T) {
	ha, st := versionedHarness(t)
	dbtest.SeedRegularUser(t, ha.store, "bob@test.local", "BobPass!1")
	bobPut := func(body string) {
		resp := ha.req(t, http.MethodPut, "/dav/depo/s.txt", "bob@test.local", "BobPass!1", body, nil)
		require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, resp.StatusCode)
	}
	ha.officePut(t, "s.txt", "alice 1")
	ha.officePut(t, "s.txt", "") // alice's save begins
	bobPut("bob 1")              // bob's lands inside it
	ha.officePut(t, "s.txt", "alice 2")
	assert.Equal(t, []string{"alice 1", "", "bob 1"}, ha.versionBodies(t, st, "s.txt"))
}
