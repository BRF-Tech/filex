package dav

// GitHub #197, task #541: a program that saves by replacing the file instead
// of writing into it.
//
// Excel, Word and PowerPoint never write into the document they have open.
// They write the new copy under a name of their own, move the document out of
// the way, move the new copy onto its name and delete the old one:
//
//	PUT    FB12D600              (the new copy)
//	MOVE   x.xlsx -> 70A59A43.tmp
//	MOVE   FB12D600 -> x.xlsx
//	DELETE 70A59A43.tmp
//
// Measured on 0.73.0 (the report, and these tests before the fix): the name
// came back with a new catalogue row every save, so the document had no
// version history at all, and every save left the previous copy in the trash
// under a name nobody could recognise. rclone's file cache sends the same save
// in another order (the new copy is uploaded only after its write-back delay,
// straight to the document's name), and a Linux editor's save is one MOVE
// over the document with Overwrite: T. All three must keep the document: the
// same row, its old bytes as a version, nothing in the trash.

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// versionedHarness is newHarness with versions kept on overwrite, as a server
// with its versioning service wires it (api.BuildRouter).
func versionedHarness(t *testing.T) (*harness, *model.Storage) {
	t.Helper()
	ha := newHarness(t)
	st := ha.addStorage(t, "depo", false, false)
	vs := versioning.New(ha.store, ha.resolver)
	writehook.ConfigureOverwriteGuard(vs.GuardOverwrite)
	writehook.ConfigureKeepAsVersion(vs.KeepAsVersion)
	t.Cleanup(func() {
		writehook.ConfigureOverwriteGuard(nil)
		writehook.ConfigureKeepAsVersion(nil)
	})
	return ha, st
}

func (ha *harness) officePut(t *testing.T, rel, body string) {
	t.Helper()
	resp := ha.req(t, http.MethodPut, "/dav/depo/"+rel, ha.adminEmail, ha.adminPass, body, nil)
	require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, resp.StatusCode, "PUT %s", rel)
}

func (ha *harness) officeMove(t *testing.T, from, to string, overwrite bool) {
	t.Helper()
	ow := "F"
	if overwrite {
		ow = "T"
	}
	resp := ha.req(t, "MOVE", "/dav/depo/"+from, ha.adminEmail, ha.adminPass, "",
		map[string]string{"Destination": ha.srv.URL + "/dav/depo/" + to, "Overwrite": ow})
	require.Contains(t, []int{http.StatusCreated, http.StatusNoContent}, resp.StatusCode, "MOVE %s -> %s", from, to)
}

func (ha *harness) officeDel(t *testing.T, rel string) {
	t.Helper()
	resp := ha.req(t, http.MethodDelete, "/dav/depo/"+rel, ha.adminEmail, ha.adminPass, "", nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, "DELETE %s", rel)
}

func (ha *harness) officeGet(t *testing.T, rel string) string {
	t.Helper()
	resp := ha.req(t, http.MethodGet, "/dav/depo/"+rel, ha.adminEmail, ha.adminPass, "", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, "GET %s", rel)
	return bodyString(t, resp)
}

// keptDocument asserts what a save by replacement must leave: the document's
// own row at rel with the new bytes, the bytes it had before as its newest
// version, and nothing in the trash.
func (ha *harness) keptDocument(t *testing.T, st *model.Storage, rel string, before *model.Node, oldBody, newBody string) {
	t.Helper()
	ctx := context.Background()
	assert.Equal(t, newBody, ha.officeGet(t, rel))
	now := ha.nodeByPath(t, st.ID, rel)
	require.NotNil(t, now, "the document has no row")
	assert.Equal(t, before.ID, now.ID,
		"the save gave the document a new row: its versions, shares, comments, tags and star stayed on the old one")
	assert.Equal(t, int64(len(newBody)), now.Size)

	vs, err := ha.store.ListNodeVersions(ctx, before.ID)
	require.NoError(t, err)
	require.Len(t, vs, 1, "the document has no version of what it was before the save")
	drv, err := ha.resolver(st.ID)
	require.NoError(t, err)
	rc, err := drv.Read(ctx, vs[0].StorageKey)
	require.NoError(t, err)
	old, err := io.ReadAll(rc)
	_ = rc.Close()
	require.NoError(t, err)
	assert.Equal(t, oldBody, string(old), "the version is not the document's previous content")

	_, total, err := ha.store.ListTrashed(ctx, &st.ID, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, 0, total, "the save left its previous copy in the trash under a temporary name")
}

// Excel over rclone (no file cache, or a copy already uploaded) and over any
// WebDAV client that sends the program's own steps as they come.
func TestOfficeSaveByReplacementKeepsTheDocument(t *testing.T) {
	ha, st := versionedHarness(t)
	ha.officePut(t, "rapor.xlsx", "birinci")
	before := ha.nodeByPath(t, st.ID, "rapor.xlsx")
	require.NotNil(t, before)

	ha.officePut(t, "FB12D600", "ikinci sürüm")
	ha.officeMove(t, "rapor.xlsx", "70A59A43.tmp", false)
	ha.officeMove(t, "FB12D600", "rapor.xlsx", false)
	ha.officeDel(t, "70A59A43.tmp")

	ha.keptDocument(t, st, "rapor.xlsx", before, "birinci", "ikinci sürüm")
	assert.Nil(t, ha.nodeByPath(t, st.ID, "FB12D600"))
	assert.Nil(t, ha.nodeByPath(t, st.ID, "70A59A43.tmp"))

	// The next save is the same dance again, and adds the next version.
	ha.officePut(t, "A73EC600", "üçüncü sürüm")
	ha.officeMove(t, "rapor.xlsx", "5CE24B0C.tmp", false)
	ha.officeMove(t, "A73EC600", "rapor.xlsx", false)
	ha.officeDel(t, "5CE24B0C.tmp")
	assert.Equal(t, "üçüncü sürüm", ha.officeGet(t, "rapor.xlsx"))
	again := ha.nodeByPath(t, st.ID, "rapor.xlsx")
	require.NotNil(t, again)
	assert.Equal(t, before.ID, again.ID)
	vs, err := ha.store.ListNodeVersions(context.Background(), before.ID)
	require.NoError(t, err)
	assert.Len(t, vs, 2)
}

// rclone's file cache: the document is moved away and the old copy deleted at
// once, and the new copy is uploaded straight to the document's name a few
// seconds later (--vfs-write-back).
func TestCachedSaveByReplacementKeepsTheDocument(t *testing.T) {
	ha, st := versionedHarness(t)
	ha.officePut(t, "sunum.pptx", "eski slaytlar")
	before := ha.nodeByPath(t, st.ID, "sunum.pptx")
	require.NotNil(t, before)

	ha.officeMove(t, "sunum.pptx", "C769690C.tmp", false)
	ha.officeDel(t, "C769690C.tmp")
	ha.officePut(t, "sunum.pptx", "yeni slaytlar")

	ha.keptDocument(t, st, "sunum.pptx", before, "eski slaytlar", "yeni slaytlar")
}

// A Linux editor's save over a WebDAV mount (rclone, davfs2): the new copy
// under a temporary name, then one MOVE over the document with Overwrite: T.
func TestSaveByMoveOverTheDocumentKeepsIt(t *testing.T) {
	ha, st := versionedHarness(t)
	ha.officePut(t, "notlar.txt", "dün")
	before := ha.nodeByPath(t, st.ID, "notlar.txt")
	require.NotNil(t, before)

	ha.officePut(t, ".notlar.txt.swp", "bugün")
	ha.officeMove(t, ".notlar.txt.swp", "notlar.txt", true)

	ha.keptDocument(t, st, "notlar.txt", before, "dün", "bugün")
	assert.Nil(t, ha.nodeByPath(t, st.ID, ".notlar.txt.swp"))
}

// A MOVE and a COPY without the Overwrite header, as macOS sends them, replace
// what is there (RFC 4918 §10.6), and what was there is kept all the same.
func TestReplacingWithoutTheHeaderKeepsTheDocument(t *testing.T) {
	for _, method := range []string{"MOVE", "COPY"} {
		t.Run(method, func(t *testing.T) {
			ha, st := versionedHarness(t)
			ha.officePut(t, "notlar.txt", "dün")
			before := ha.nodeByPath(t, st.ID, "notlar.txt")
			require.NotNil(t, before)
			ha.officePut(t, "yeni.txt", "bugün")
			to := map[string]string{"Destination": ha.srv.URL + "/dav/depo/notlar.txt"}

			to["Overwrite"] = "F"
			resp := ha.req(t, method, "/dav/depo/yeni.txt", ha.adminEmail, ha.adminPass, "", to)
			require.Equal(t, http.StatusPreconditionFailed, resp.StatusCode)
			require.Equal(t, "dün", ha.officeGet(t, "notlar.txt"))

			delete(to, "Overwrite")
			resp = ha.req(t, method, "/dav/depo/yeni.txt", ha.adminEmail, ha.adminPass, "", to)
			require.Equal(t, http.StatusNoContent, resp.StatusCode)
			ha.keptDocument(t, st, "notlar.txt", before, "dün", "bugün")
		})
	}
}
