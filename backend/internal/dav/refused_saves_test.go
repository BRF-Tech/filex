package dav

// Task #632: a save the server refuses, sent the way programs on Windows send
// it. Windows' WebDAV client makes a new file with an empty PUT, answers the
// program that the content is written, and sends it later; the program never
// hears that this PUT was refused. The next steps of the save are requests of
// their own, and each was carried out:
//
//	LOCK R | GET R | PUT N (empty) | LOCK N | HEAD N | PUT N 507 | UNLOCK N |
//	UNLOCK R | MOVE R -> O | MOVE N -> R | DELETE O
//
// The document R was the empty N from then on, and no step had failed.
// `cmd copy` onto a document deletes it when the content is refused. The
// orders below are the ones a server's request log had.

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

const (
	oldReport = "the report as it was"
	newReport = "the report as it was, and a chapter more than there is room for"
)

// winDrive is a drive mapped to the storage depo by permUser.
type winDrive struct {
	t    *testing.T
	ha   *harness
	st   *model.Storage
	root string
	uid  int64
	q    *quota.Service
}

func newWinDrive(t *testing.T) *winDrive {
	t.Helper()
	// The journal of saves (protocolsync/replacesave.go) knows a new file by its
	// storage, its row and the second it was made in: one catalogue in one
	// process, as filex runs. The test before this one has the same ids in a
	// database of its own, so its second has to be over.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	ha, st := versionedHarness(t)
	ha.h.cfg.Quota = quota.New(ha.store)
	ha.h.cfg.Versions = versioning.New(ha.store, ha.resolver)
	bin := trash.New(ha.store, ha.resolver, nil)
	ha.h.cfg.Untrash = func(ctx context.Context, _, nodeID int64) error { return bin.Restore(ctx, nodeID) }
	addPermUser(t, ha)
	u, err := ha.store.GetUserByEmail(context.Background(), permUser)
	require.NoError(t, err)
	d := &winDrive{t: t, ha: ha, st: st, root: ha.storageRoot(t, st), uid: u.ID, q: ha.h.cfg.Quota}
	require.Equal(t, http.StatusCreated, d.do(http.MethodPut, "report.docx", oldReport, nil))
	return d
}

// addPermUser makes the plain account the tests sign in with.
func addPermUser(t *testing.T, ha *harness) {
	t.Helper()
	dbtest.SeedRegularUser(t, ha.store, permUser, permPass)
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)
}

func (d *winDrive) rule(s model.PermRuleSettings) {
	d.t.Helper()
	ctx := context.Background()
	role, err := d.ha.store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Policy", Enabled: true, Settings: s, Permissions: perm.Standard.Strings(),
	})
	require.NoError(d.t, err)
	require.NoError(d.t, d.ha.store.SetUserCustomRole(ctx, d.uid, role.ID))
	perm.Invalidate()
	d.t.Cleanup(perm.Invalidate)
}

// room leaves the account n bytes.
func (d *winDrive) room(n int64) {
	d.t.Helper()
	ctx := context.Background()
	require.NoError(d.t, d.q.AddUsage(ctx, d.uid, 1000))
	snap, err := d.q.Get(ctx, d.uid)
	require.NoError(d.t, err)
	require.NoError(d.t, d.q.SetQuota(ctx, d.uid, snap.UsedBytes+n))
}

func (d *winDrive) ask(method, rel, body string, hdr map[string]string) (int, string) {
	d.t.Helper()
	resp := d.ha.req(d.t, method, "/dav/depo/"+rel, permUser, permPass, body, hdr)
	return resp.StatusCode, bodyString(d.t, resp)
}

func (d *winDrive) do(method, rel, body string, hdr map[string]string) int {
	d.t.Helper()
	status, _ := d.ask(method, rel, body, hdr)
	return status
}

func (d *winDrive) lock(rel string) (int, map[string]string) {
	d.t.Helper()
	resp := d.ha.req(d.t, "LOCK", "/dav/depo/"+rel, permUser, permPass, lockBody, map[string]string{"Timeout": "Second-3600"})
	return resp.StatusCode, map[string]string{"If": "(" + resp.Header.Get("Lock-Token") + ")"}
}

func (d *winDrive) unlock(rel string, held map[string]string) {
	d.t.Helper()
	d.do("UNLOCK", rel, "", map[string]string{"Lock-Token": strings.Trim(held["If"], "()")})
}

func (d *winDrive) move(from, to string) int {
	d.t.Helper()
	return d.do("MOVE", from, "", map[string]string{"Destination": "/dav/depo/" + to, "Overwrite": "F"})
}

// create is what opening a new file for writing sends; false: the program is
// told at once.
func (d *winDrive) create(rel string) (map[string]string, bool) {
	d.t.Helper()
	if d.do(http.MethodPut, rel, "", nil) >= 400 {
		return nil, false
	}
	status, held := d.lock(rel)
	return held, status < 400
}

// word is one save as Word sends it. It answers whether the program was told
// that the save failed: by any step but the PUT of the content.
func (d *winDrive) word(body string) (told bool) {
	d.t.Helper()
	const n, r, o = "~WRD0001.tmp", "report.docx", "~WRL0001.tmp"
	status, doc := d.lock(r)
	if status >= 400 {
		return true
	}
	d.do(http.MethodGet, r, "", nil)
	held, ok := d.create(n)
	if ok {
		d.do(http.MethodHead, n, "", nil)
		if d.do(http.MethodPut, n, body, held) < 400 {
			d.do("PROPPATCH", n, timesBody, held)
		}
		d.unlock(n, held)
	}
	d.unlock(r, doc)
	if !ok || d.move(r, o) >= 400 || d.move(n, r) >= 400 {
		return true
	}
	return d.do(http.MethodDelete, o, "", nil) >= 400
}

// replaceFile is one save through Windows' ReplaceFile.
func (d *winDrive) replaceFile(body string) (told bool) {
	d.t.Helper()
	const n, r, o = "report.new", "report.docx", "report.bak"
	status, doc := d.lock(r)
	if status >= 400 {
		return true
	}
	held, ok := d.create(n)
	if ok {
		d.do(http.MethodPut, n, body, held)
		d.unlock(n, held)
	}
	d.unlock(r, doc)
	if !ok {
		return true
	}
	status, held = d.lock(n)
	if status >= 400 {
		return true
	}
	if d.do("PROPPATCH", n, timesBody, held) >= 400 {
		d.unlock(n, held)
		return true
	}
	return d.move(r, o) >= 400 || d.do("MOVE", n, "", map[string]string{
		"Destination": "/dav/depo/" + r, "Overwrite": "F", "If": held["If"]}) >= 400 ||
		d.do(http.MethodDelete, o, "", nil) >= 400
}

func (d *winDrive) unharmed(what string) {
	d.t.Helper()
	b, err := os.ReadFile(filepath.Join(d.root, "report.docx"))
	require.NoError(d.t, err, "%s: the document is not at its name", what)
	assert.Equal(d.t, oldReport, string(b), "%s: the document lost its content", what)
}

func TestARefusedSave_NeverReplacesTheDocument(t *testing.T) {
	limits := map[string]func(d *winDrive){
		"quota full":        func(d *winDrive) { d.room(0) },
		"quota almost full": func(d *winDrive) { d.room(30) },
		"larger than the account may upload": func(d *winDrive) {
			n := int64(30)
			d.rule(model.PermRuleSettings{MaxUploadBytes: &n})
		},
	}
	for name, limit := range limits {
		for how, save := range map[string]func(*winDrive, string) bool{"Word": (*winDrive).word, "ReplaceFile": (*winDrive).replaceFile} {
			t.Run(name+"/"+how, func(t *testing.T) {
				d := newWinDrive(t)
				limit(d)
				assert.True(t, save(d, newReport), "no step of the save told the program that it failed")
				d.unharmed(how)
			})
		}
	}
}

// The same saves with room for them, and one that is made again after the
// person made room, under the same names.
func TestARefusedSave_TheNextOneIsNotHeldBack(t *testing.T) {
	d := newWinDrive(t)
	require.False(t, d.word("second"))
	require.False(t, d.replaceFile("third"))
	require.NoError(t, d.q.SetQuota(context.Background(), d.uid, 1))
	require.True(t, d.word(newReport))
	require.NoError(t, d.q.SetQuota(context.Background(), d.uid, 0))
	require.False(t, d.word(newReport), "a save after room was made")
	b, err := os.ReadFile(filepath.Join(d.root, "report.docx"))
	require.NoError(t, err)
	assert.Equal(t, newReport, string(b))
}

// A copy onto the document through the same names and an empty file that was
// always empty: nothing was refused, so nothing is held back.
func TestAnEmptyFileMayStillReplaceADocument(t *testing.T) {
	d := newWinDrive(t)
	require.Equal(t, http.StatusCreated, d.do(http.MethodPut, "empty.docx", "", nil))
	require.Less(t, d.do("MOVE", "empty.docx", "", map[string]string{"Destination": "/dav/depo/report.docx", "Overwrite": "T"}), 300)
}

// `copy new.docx W:\report.docx`: the content is refused, and Windows deletes
// what it could not write - the document that was there.
func TestARefusedCopy_LeavesTheDocumentThere(t *testing.T) {
	d := newWinDrive(t)
	d.room(30)
	status, held := d.lock("report.docx")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, http.StatusMultiStatus, d.do("PROPPATCH", "report.docx", timesBody, held))
	d.do(http.MethodHead, "report.docx", "", nil)
	require.Equal(t, http.StatusInsufficientStorage, d.do(http.MethodPut, "report.docx", newReport, held))
	status, text := d.ask(http.MethodDelete, "report.docx", "", held)
	assert.Equal(t, http.StatusInsufficientStorage, status, "the DELETE of the copy that failed: %s", text)
	d.unharmed("copy")
	d.unlock("report.docx", held)
	assert.Equal(t, http.StatusNoContent, d.do(http.MethodDelete, "report.docx", "", nil), "a person may delete it to make room")
}

// A copy to a new name leaves nothing behind: what is deleted is the empty
// file the copy made.
func TestARefusedCopy_OfANewFileCleansUp(t *testing.T) {
	d := newWinDrive(t)
	d.room(30)
	held, ok := d.create("new.docx")
	require.True(t, ok)
	require.Equal(t, http.StatusInsufficientStorage, d.do(http.MethodPut, "new.docx", newReport, held))
	assert.Equal(t, http.StatusNoContent, d.do(http.MethodDelete, "new.docx", "", held))
	assert.NoFileExists(t, filepath.Join(d.root, "new.docx"))
}

// No room at all is known before a byte is sent: the empty file is refused,
// which a program is told, and so is the LOCK that would make one. What is
// there is still opened, emptied and deleted.
func TestNoRoomAtAllIsSaidWhenTheFileIsMade(t *testing.T) {
	d := newWinDrive(t)
	d.room(0)
	status, text := d.ask(http.MethodPut, "new.docx", "", nil)
	assert.Equal(t, http.StatusInsufficientStorage, status, text)
	status, _ = d.lock("new.docx")
	assert.Equal(t, http.StatusInsufficientStorage, status)
	assert.NoFileExists(t, filepath.Join(d.root, "new.docx"))
	status, held := d.lock("report.docx")
	require.Equal(t, http.StatusOK, status)
	assert.Less(t, d.do(http.MethodPut, "report.docx", "", held), 300, "a file made empty needs no room")
	assert.Equal(t, http.StatusNoContent, d.do(http.MethodDelete, "report.docx", "", held))
}

// The per-file limit has its own answer: 413 and its own words, whether the
// size was announced or not. It was "507 quota exceeded".
func TestAFileOverTheAccountsUploadLimitIs413(t *testing.T) {
	d := newWinDrive(t)
	n := int64(30)
	d.rule(model.PermRuleSettings{MaxUploadBytes: &n})
	status, text := d.ask(http.MethodPut, "big.docx", newReport, nil)
	assert.Equal(t, http.StatusRequestEntityTooLarge, status)
	assert.Contains(t, text, "upload limit")

	req, err := http.NewRequest(http.MethodPut, d.ha.srv.URL+"/dav/depo/big.docx", iotest{strings.NewReader(newReport)})
	require.NoError(t, err)
	req.SetBasicAuth(permUser, permPass)
	req.ContentLength = -1
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
	assert.Contains(t, string(b), "upload limit")
}
