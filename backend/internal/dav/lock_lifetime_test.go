package dav

// When a WebDAV lock ends without an UNLOCK (GitHub #194, task #529).
//
// ⚠⚠ Windows' save window makes the file it is asked to save, locks it and
// deletes it again, to see whether the name can be written; the program then
// saves. The DELETE left the lock behind - x/net/webdav checks a lock before a
// DELETE or a MOVE and never ends one - so the save after it was answered 423
// for as long as the lock lived (an hour): nothing new could be saved onto a
// mapped drive from Notepad or Excel. RFC 4918 §6.1: a request that leaves a
// lock's root with nothing at it ends that lock. internal/davlock does it, for
// every WebDAV server filex has.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

const lockRequest = `<?xml version="1.0" encoding="utf-8"?>
<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner><D:href>alice</D:href></D:owner></D:lockinfo>`

// lockTable is the lock table as the next start of the server would find it.
type lockTable struct{ store db.Store }

func newLockHarness(t *testing.T) (*harness, lockTable) {
	t.Helper()
	ha := newHarness(t)
	return ha, lockTable{store: ha.store}
}

// do is one request by the administrator; it answers the status alone.
func (ha *harness) do(t *testing.T, method, path, body string, hdr map[string]string) int {
	t.Helper()
	resp := ha.req(t, method, path, ha.adminEmail, ha.adminPass, body, hdr)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// lock takes a lock the way Windows does (an hour, no Depth: infinity) and
// returns the If header that presents it.
func (ha *harness) lock(t *testing.T, path string, hdr map[string]string) (ifHeader, token string) {
	t.Helper()
	h := map[string]string{"Timeout": "Second-3600"}
	for k, v := range hdr {
		h[k] = v
	}
	resp := ha.req(t, "LOCK", path, ha.adminEmail, ha.adminPass, lockRequest, h)
	_ = resp.Body.Close()
	require.Less(t, resp.StatusCode, 300, "LOCK %s", path)
	token = resp.Header.Get("Lock-Token")
	require.NotEmpty(t, token)
	return "(" + token + ")", token
}

// lockedRoots answers what is locked, as /storage/path.
func lockedRoots(t *testing.T, table lockTable) []string {
	t.Helper()
	ctx := context.Background()
	sts, err := table.store.ListStorages(ctx)
	require.NoError(t, err)
	var out []string
	for _, st := range sts {
		on, err := table.store.FileLocksIn(ctx, st.ID, time.Now().UnixMilli())
		require.NoError(t, err)
		for _, l := range on {
			out = append(out, strings.TrimSuffix("/"+st.Name+"/"+l.Rel, "/"))
		}
	}
	sort.Strings(out)
	return out
}

// davURL is a storage path as a client writes it in a request line.
func davURL(p string) string { return (&url.URL{Path: p}).EscapedPath() }

// The report's own sequence, request for request.
func TestAFileCanBeSavedAgainAfterItsLockedCopyWasDeleted(t *testing.T) {
	for _, name := range []string{
		"direct-test.txt",
		"yeni belge ğüşİıö çalışma.txt",
		"100% & 50%25 #1.txt",
		"새 문서.hwp",
	} {
		t.Run(name, func(t *testing.T) {
			ha, table := newLockHarness(t)
			ha.addStorage(t, "depo", false, false)
			p := davURL("/dav/depo/" + name)

			require.Equal(t, http.StatusNotFound, ha.do(t, "PROPFIND", p, "", map[string]string{"Depth": "0"}))
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, p, "", nil))
			ifHdr, token := ha.lock(t, p, nil)
			require.Equal(t, []string{"/depo/" + name}, lockedRoots(t, table))
			require.Equal(t, http.StatusNoContent, ha.do(t, http.MethodDelete, p, "", map[string]string{"If": ifHdr}))

			require.Empty(t, lockedRoots(t, table), "the deleted file's lock is still in the lock table")
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, p, "the text", nil),
				"the name of a deleted file could not be saved to")
			require.Equal(t, http.StatusMultiStatus, ha.do(t, "PROPFIND", p, "", map[string]string{"Depth": "0"}))

			// The new file is nobody's: the old token names no lock, and a new
			// one can be taken.
			require.Equal(t, http.StatusConflict, ha.do(t, "UNLOCK", p, "", map[string]string{"Lock-Token": token}))
			ha.lock(t, p, nil)
		})
	}
}

// A lock does not travel with a MOVE (RFC 4918 §7.5), and nothing is left at
// the old name for it to be on: Office saves by renaming the document away and
// a new file onto its name.
func TestAMovedFilesLockStaysNowhere(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/rapor.docx", "v1", nil))
	ifHdr, _ := ha.lock(t, "/dav/depo/rapor.docx", nil)
	// The token of the file it moves; nobody has locked the name it moves to.
	require.Equal(t, http.StatusCreated, ha.do(t, "MOVE", "/dav/depo/rapor.docx", "",
		map[string]string{"If": ifHdr, "Destination": "/dav/depo/~WRL0001.tmp", "Overwrite": "F"}))
	require.Empty(t, lockedRoots(t, table), "the lock stayed on a name with nothing at it, or travelled")
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/rapor.docx", "v2", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/~WRL0001.tmp", "v1 again", nil))
}

// A whole folder moved: the locks on what was in it end with their names.
func TestAMovedFoldersLocksEnd(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	for _, p := range []string{"/dav/depo/a", "/dav/depo/a/alt", "/dav/depo/ab"} {
		require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", p, "", nil))
	}
	for _, p := range []string{"/dav/depo/a/1.txt", "/dav/depo/a/alt/2.txt", "/dav/depo/ab/3.txt"} {
		require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, p, "x", nil))
		ha.lock(t, p, nil)
	}
	require.Equal(t, http.StatusCreated, ha.do(t, "MOVE", "/dav/depo/a", "", map[string]string{"Destination": "/dav/depo/b"}))
	require.Equal(t, []string{"/depo/ab/3.txt"}, lockedRoots(t, table))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/b/1.txt", "free", nil), "a lock travelled with the folder")
	require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", "/dav/depo/a", "", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/a/1.txt", "free", nil), "a lock stayed on the old name")
}

// A folder's DELETE ends the locks below it and no other: not the next
// folder's whose name starts the same, not another case's, not the one on the
// folder above.
func TestADeletedFoldersLocksEndAndNoOthers(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	mk := func(p string) { require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", p, "", nil), p) }
	put := func(p string) {
		require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, p, "x", nil), p)
	}
	mk("/dav/depo/ust")
	mk("/dav/depo/ust/a")
	mk("/dav/depo/ust/a/alt%20ı")
	mk("/dav/depo/ust/ab")
	locked := []string{"/dav/depo/ust/a/1.txt", "/dav/depo/ust/a/alt%20ı/2.txt", "/dav/depo/ust/ab/3.txt", "/dav/depo/ust/a.txt"}
	for _, p := range locked {
		put(p)
		ha.lock(t, p, map[string]string{"Depth": "0"})
	}
	ifHdr, _ := ha.lock(t, "/dav/depo/ust/a", map[string]string{"Depth": "0"})
	ha.lock(t, "/dav/depo/ust", map[string]string{"Depth": "0"})
	require.Len(t, lockedRoots(t, table), 6)

	// Not without the folder's own lock...
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodDelete, "/dav/depo/ust/a", "", nil))
	require.Len(t, lockedRoots(t, table), 6, "a refused DELETE ended locks")
	// ...and with it, all that goes with the folder and nothing else.
	require.Equal(t, http.StatusNoContent, ha.do(t, http.MethodDelete, "/dav/depo/ust/a", "", map[string]string{"If": ifHdr}))
	require.Equal(t, []string{"/depo/ust", "/depo/ust/a.txt", "/depo/ust/ab/3.txt"}, lockedRoots(t, table))

	mk("/dav/depo/ust/a")
	mk("/dav/depo/ust/a/alt%20ı")
	put("/dav/depo/ust/a/1.txt")
	put("/dav/depo/ust/a/alt%20ı/2.txt")
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/ust/ab/3.txt", "y", nil))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/ust/a.txt", "y", nil))
}

// One lock on a folder, everything below it: a file deleted under it does not
// end it.
func TestAFoldersLockOutlivesAFileDeletedUnderIt(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", "/dav/depo/proje", "", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/proje/a.txt", "x", nil))
	ifHdr, _ := ha.lock(t, "/dav/depo/proje", map[string]string{"Depth": "infinity"})

	require.Equal(t, http.StatusNoContent, ha.do(t, http.MethodDelete, "/dav/depo/proje/a.txt", "", map[string]string{"If": ifHdr}))
	require.Equal(t, []string{"/depo/proje"}, lockedRoots(t, table))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/proje/a.txt", "y", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/proje/a.txt", "y", map[string]string{"If": ifHdr}))
}

// Somebody else's lock still stops a DELETE and a MOVE, and they leave it.
func TestSomebodyElsesLockStillStopsADelete(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/a.txt", "alice's", nil))
	ifHdr, _ := ha.lock(t, "/dav/depo/a.txt", nil)

	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodDelete, "/dav/depo/a.txt", "", nil))
	require.Equal(t, http.StatusPreconditionFailed, ha.do(t, http.MethodDelete, "/dav/depo/a.txt", "",
		map[string]string{"If": "(<opaquelocktoken:00000000000000000000000000000000>)"}))
	require.Equal(t, http.StatusLocked, ha.do(t, "MOVE", "/dav/depo/a.txt", "", map[string]string{"Destination": "/dav/depo/b.txt"}))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/a.txt", "bob's", nil))
	require.Equal(t, []string{"/depo/a.txt"}, lockedRoots(t, table))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/a.txt", "alice's again", map[string]string{"If": ifHdr}))
}

// A DELETE that is refused - the account may not, an app froze the file, the
// storage is read-only - ends no lock: the file is still there.
func TestARefusedDeleteEndsNoLock(t *testing.T) {
	ha, table := newLockHarness(t)
	st := ha.addStorage(t, "depo", false, true)
	root := ha.storageRoot(t, st)
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/a.txt", "x", nil))
	ifHdr, _ := ha.lock(t, "/dav/depo/a.txt", nil)

	ctx := context.Background()
	uid := dbtest.SeedUserWithRole(t, ha.store, "viewer@example.com", "viewer-password", model.RoleUser)
	_, err := ha.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, UserID: uid, PathPrefix: "", IsDir: true, Level: model.GrantViewer})
	require.NoError(t, err)
	resp := ha.req(t, http.MethodDelete, "/dav/depo/a.txt", "viewer@example.com", "viewer-password", "", map[string]string{"If": ifHdr})
	_ = resp.Body.Close()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Equal(t, []string{"/depo/a.txt"}, lockedRoots(t, table))

	st.ReadOnly = true
	require.NoError(t, ha.store.UpdateStorage(ctx, st))
	require.Equal(t, http.StatusForbidden, ha.do(t, http.MethodDelete, "/dav/depo/a.txt", "", map[string]string{"If": ifHdr}))
	require.Equal(t, []string{"/depo/a.txt"}, lockedRoots(t, table))
	require.FileExists(t, filepath.Join(root, "a.txt"))
}

// stuckDriver deletes for good (no Move, no Copy: no trash), one object at a
// time, and refuses one named stuck.
type stuckDriver struct{ noMoveDriver }

func (d *stuckDriver) Name() string { return "stuck" }
func (d *stuckDriver) Delete(ctx context.Context, p string) error {
	if strings.Contains(p, "stuck") {
		return errors.New("the storage refuses this one")
	}
	return d.noMoveDriver.Delete(ctx, p)
}

func init() { storage.Register("stuck", func() storage.Driver { return &stuckDriver{} }) }

// A folder that was deleted only half: the locks of what went are gone, the
// locks of what is still there are not.
func TestAHalfDeletedFolderKeepsTheLocksOfWhatIsStillThere(t *testing.T) {
	ha, table := newLockHarness(t)
	st := ha.addStorageDriver(t, "depo", "stuck")
	root := ha.storageRoot(t, st)
	require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", "/dav/depo/d", "", nil))
	for _, n := range []string{"a.txt", "stuck.txt"} {
		require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/d/"+n, "x", nil))
		ha.lock(t, "/dav/depo/d/"+n, nil)
	}
	got := ha.do(t, http.MethodDelete, "/dav/depo/d", "", nil)
	require.GreaterOrEqual(t, got, 400, "the DELETE did not report its failure")
	require.FileExists(t, filepath.Join(root, "d", "stuck.txt"))

	want := []string{"/depo/d/stuck.txt"}
	if _, err := os.Stat(filepath.Join(root, "d", "a.txt")); err == nil {
		want = []string{"/depo/d/a.txt", "/depo/d/stuck.txt"}
	}
	require.Equal(t, want, lockedRoots(t, table))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/d/stuck.txt", "y", nil))
}

// A file put in the place of a locked one (MOVE or COPY with Overwrite: T) is
// under that lock (RFC 4918 §7.5: the moved resource joins the destination's
// lock): whoever holds it goes on saving with it. x/net/webdav removes the
// destination first, which must not end the lock.
func TestAnOverwrittenFileKeepsItsLock(t *testing.T) {
	for _, method := range []string{"MOVE", "COPY"} {
		t.Run(method, func(t *testing.T) {
			ha, table := newLockHarness(t)
			ha.addStorage(t, "depo", false, false)
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/belge.odt", "old", nil))
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/belge.tmp", "new", nil))
			ifHdr, _ := ha.lock(t, "/dav/depo/belge.odt", nil)
			dest := ha.srv.URL + "/dav/depo/belge.odt"

			// Not without it.
			require.Equal(t, http.StatusLocked, ha.do(t, method, "/dav/depo/belge.tmp", "", map[string]string{"Destination": dest, "Overwrite": "T"}))
			got := ha.do(t, method, "/dav/depo/belge.tmp", "",
				map[string]string{"Destination": dest, "Overwrite": "T", "If": "<" + dest + "> " + ifHdr})
			require.Equal(t, http.StatusNoContent, got)
			require.Equal(t, []string{"/depo/belge.odt"}, lockedRoots(t, table))
			require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/belge.odt", "bob's", nil))
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/belge.odt", "newer", map[string]string{"If": ifHdr}))
		})
	}
}

// A folder put in the place of another one: the locks on what the new one has
// too stay, the rest end.
func TestAnOverwrittenFolderKeepsTheLocksOfWhatIsThereAgain(t *testing.T) {
	for _, method := range []string{"MOVE", "COPY"} {
		t.Run(method, func(t *testing.T) {
			ha, table := newLockHarness(t)
			ha.addStorage(t, "depo", false, false)
			for _, d := range []string{"yeni", "eski"} {
				require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", "/dav/depo/"+d, "", nil))
				require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/"+d+"/ortak.txt", d, nil))
			}
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/eski/yalniz.txt", "x", nil))
			ha.lock(t, "/dav/depo/eski/ortak.txt", nil)
			ha.lock(t, "/dav/depo/eski/yalniz.txt", nil)

			require.Equal(t, http.StatusNoContent, ha.do(t, method, "/dav/depo/yeni", "", map[string]string{"Destination": "/dav/depo/eski", "Overwrite": "T"}))
			require.Equal(t, []string{"/depo/eski/ortak.txt"}, lockedRoots(t, table))
			require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/eski/yalniz.txt", "new", nil))
		})
	}
}

// After the DELETE the server restarts: the lock does not come back.
func TestADeletedFilesLockDoesNotComeBackWithARestart(t *testing.T) {
	ha, _ := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	for _, n := range []string{"giden.txt", "kalan.txt"} {
		require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/"+n, "x", nil))
	}
	ifGone, _ := ha.lock(t, "/dav/depo/giden.txt", nil)
	ifKept, _ := ha.lock(t, "/dav/depo/kalan.txt", nil)
	require.Equal(t, http.StatusNoContent, ha.do(t, http.MethodDelete, "/dav/depo/giden.txt", "", map[string]string{"If": ifGone}))

	ha.h.locks = ha.afterRestart()

	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/giden.txt", "y", nil))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/kalan.txt", "y", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/kalan.txt", "y", map[string]string{"If": ifKept}))
}

// A request that presents no lock takes one for its own length (x/net/webdav
// confirmLocks), without an end. ⚠ It was written to the lock table with the
// clients' own: a server stopped in the middle of an upload came back with a
// lock on that path nobody has the token of and that never runs out.
func TestAnInterruptedUploadLeavesNoLockForTheNextStart(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)

	body, feed := io.Pipe()
	// Whatever happens below, the upload ends with the test: a body nobody
	// closes keeps its connection open, and the server's Close waits for it
	// for good (a failed check hung the package for 23 minutes under -race).
	t.Cleanup(func() { _ = feed.CloseWithError(errors.New("the test is over")) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		r, err := http.NewRequest(http.MethodPut, ha.srv.URL+"/dav/depo/buyuk.bin", body)
		if err != nil {
			return
		}
		r.SetBasicAuth(ha.adminEmail, ha.adminPass)
		if resp, err := ha.srv.Client().Do(r); err == nil {
			_ = resp.Body.Close()
		}
	}()
	_, err := feed.Write([]byte("the first part"))
	require.NoError(t, err)
	// The upload is running and holds its path. A PUT is no probe for that: one
	// that got past the password check first would hold the path itself, turn
	// the upload away with 423 and leave nothing to wait for.
	require.Eventually(t, func() bool { return ha.h.locks.Running() == 1 }, 20*time.Second, 20*time.Millisecond)
	// Nobody else may write the file now.
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/buyuk.bin", "other", nil))

	// The server goes away in the middle of it, and the next one starts over
	// the same database.
	left := lockedRoots(t, table)
	mux := http.NewServeMux()
	mux.Handle(Prefix+"/", NewHandler(ha.h.cfg))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	next := *ha
	next.srv = srv
	got := next.do(t, http.MethodPut, "/dav/depo/buyuk.bin", "again", nil)
	_ = feed.Close()
	<-done

	require.Empty(t, left, "an upload's own hold on its path was written down as a lock")
	require.Equal(t, http.StatusCreated, got, "the path of an interrupted upload is locked for good")
}

// Deleted from outside WebDAV (the web page, S3, SFTP...) a file's lock stays
// with whoever took it: they still have the document open, and their next save
// - which presents the lock - must land rather than fail. The lock ends as
// ever, by UNLOCK or by its time.
func TestAFileDeletedOutsideWebDAVKeepsItsHoldersLock(t *testing.T) {
	ha, table := newLockHarness(t)
	st := ha.addStorage(t, "depo", false, false)
	root := ha.storageRoot(t, st)
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/acik.docx", "v1", nil))
	ifHdr, token := ha.lock(t, "/dav/depo/acik.docx", nil)

	require.NoError(t, os.Remove(filepath.Join(root, "acik.docx")))

	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/acik.docx", "v2", map[string]string{"If": ifHdr}),
		"the save of the document somebody still has open failed")
	require.Equal(t, http.StatusNoContent, ha.do(t, "UNLOCK", "/dav/depo/acik.docx", "", map[string]string{"Lock-Token": token}))
	require.Empty(t, lockedRoots(t, table))
}

// The sequence from many clients at once, on their own names and on one they
// share, with a folder going away under them. Under -race this is the proof
// that ending a lock and letting go of one do not step on each other; the
// statuses say that no name is left locked.
func TestEndingLocksFromManyRequestsAtOnce(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	require.Equal(t, http.StatusCreated, ha.do(t, "MKCOL", "/dav/depo/d", "", nil))

	send := func(method, path, body string, hdr map[string]string) (int, string) {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		r, err := http.NewRequest(method, ha.srv.URL+path, rdr)
		if err != nil {
			return 0, ""
		}
		r.SetBasicAuth(ha.adminEmail, ha.adminPass)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		resp, err := ha.srv.Client().Do(r)
		if err != nil {
			return 0, ""
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Lock-Token")
	}
	const clients, rounds = 8, 6
	var wg sync.WaitGroup
	var mu sync.Mutex
	var wrong []string
	for c := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own := "/dav/depo/own" + string(rune('a'+c)) + ".txt"
			for range rounds {
				for _, p := range []string{own, "/dav/depo/shared.txt", "/dav/depo/d/x" + string(rune('a'+c)) + ".txt"} {
					send(http.MethodPut, p, "", nil)
					_, token := send("LOCK", p, lockRequest, map[string]string{"Timeout": "Second-3600"})
					if token == "" {
						continue // somebody else has the shared one now
					}
					send(http.MethodDelete, p, "", map[string]string{"If": "(" + token + ")"})
					if p == own {
						if got, _ := send(http.MethodPut, p, "saved", nil); got != http.StatusCreated {
							mu.Lock()
							wrong = append(wrong, own+": the save after the DELETE = "+http.StatusText(got))
							mu.Unlock()
						}
						send(http.MethodDelete, p, "", nil)
					}
				}
				if c == 0 {
					send(http.MethodDelete, "/dav/depo/d", "", nil)
					send("MKCOL", "/dav/depo/d", "", nil)
				}
			}
		}()
	}
	wg.Wait()
	require.Empty(t, wrong)
	require.Empty(t, lockedRoots(t, table), "locks were left on names with nothing at them")
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/shared.txt", "free", nil))
}

// A storage reached by its name and by its uid is one storage: a lock taken
// through one is a lock through the other.
func TestALockHoldsByNameAndByUID(t *testing.T) {
	ha, table := newLockHarness(t)
	st := ha.addStorage(t, "depo", false, false)
	st, err := ha.store.GetStorage(context.Background(), st.ID)
	require.NoError(t, err)
	byUID := "/dav/" + st.UID + "/a.docx"
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/a.docx", "x", nil))
	ifHdr, token := ha.lock(t, byUID, nil)
	require.Equal(t, []string{"/depo/a.docx"}, lockedRoots(t, table))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/a.docx", "y", nil))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodDelete, "/dav/depo/a.docx", "", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/a.docx", "y", map[string]string{"If": ifHdr}))
	require.Equal(t, http.StatusNoContent, ha.do(t, "UNLOCK", "/dav/depo/a.docx", "", map[string]string{"Lock-Token": token}))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, byUID, "z", nil))
}

// The first start after the upgrade: whoever had a document open goes on
// saving it with the token the older filex gave out.
func TestALockOfTheOldLockFileGoesOn(t *testing.T) {
	ha, table := newLockHarness(t)
	ha.addStorage(t, "depo", false, false)
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/acik.docx", "x", nil))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dav-locks.json"), []byte(
		`[{"token":"opaquelocktoken:0123","root":"/depo/acik.docx","duration_ns":-1,"owner_xml":"<owner>a</owner>","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"}]`), 0o600))
	cfg := ha.h.cfg
	cfg.LockDir = dir
	ha.h.locks = NewHandler(cfg).locks

	require.Equal(t, []string{"/depo/acik.docx"}, lockedRoots(t, table))
	require.Equal(t, http.StatusLocked, ha.do(t, http.MethodPut, "/dav/depo/acik.docx", "bob's", nil))
	require.Equal(t, http.StatusCreated, ha.do(t, http.MethodPut, "/dav/depo/acik.docx", "saved", map[string]string{"If": "(<opaquelocktoken:0123>)"}))
}
