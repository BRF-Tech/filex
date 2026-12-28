package dav

// Every way a program saves over a document, with a refusal at every step of
// it (task #632). Whatever was refused, and whatever the program does then, the
// document's name holds the old document or the new one.
//
// Word's, ReplaceFile's and `cmd copy`'s orders are the ones a server's
// request log had. LibreOffice's, Finder's and the others are the orders those
// kinds of save are known by, not a recording.

import (
	"context"
	"fmt"
	"net"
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
)

// saveRun is one save in a folder of its own.
type saveRun struct {
	d    *winDrive
	dir  string
	held map[string]map[string]string
}

func (s *saveRun) do(method, name, body string, hdr map[string]string) int {
	all := map[string]string{}
	for k, v := range s.held[name] {
		all[k] = v
	}
	for k, v := range hdr {
		all[k] = v
	}
	return s.d.do(method, s.dir+"/"+name, body, all)
}

type saveStep struct {
	name string
	// kind: "content" is the PUT the program may not hear about, "quiet" a
	// request whose answer it does not act on.
	kind string
	do   func(s *saveRun) int
}

func sEmpty(n string) saveStep {
	return saveStep{"empty PUT " + n, "", func(s *saveRun) int { return s.do(http.MethodPut, n, "", nil) }}
}
func sBody(n string) saveStep {
	return saveStep{"PUT " + n, "content", func(s *saveRun) int { return s.do(http.MethodPut, n, newReport, nil) }}
}
func sLock(n string) saveStep {
	return saveStep{"LOCK " + n, "", func(s *saveRun) int {
		status, held := s.d.lock(s.dir + "/" + n)
		if status < 400 {
			s.held[n] = held
		}
		return status
	}}
}
func sUnlock(n string) saveStep {
	return saveStep{"UNLOCK " + n, "quiet", func(s *saveRun) int {
		if held := s.held[n]; held != nil {
			s.d.unlock(s.dir+"/"+n, held)
			delete(s.held, n)
		}
		return 204
	}}
}
func sMove(from, to, overwrite string) saveStep {
	return saveStep{"MOVE " + from + " " + to, "", func(s *saveRun) int {
		return s.do("MOVE", from, "", map[string]string{"Destination": "/dav/depo/" + s.dir + "/" + to, "Overwrite": overwrite})
	}}
}
func sDelete(n string) saveStep {
	return saveStep{"DELETE " + n, "", func(s *saveRun) int { return s.do(http.MethodDelete, n, "", nil) }}
}
func sTimes(n string) saveStep {
	return saveStep{"PROPPATCH " + n, "", func(s *saveRun) int { return s.do("PROPPATCH", n, timesBody, nil) }}
}
func sFolder(n string) saveStep {
	return saveStep{"MKCOL " + n, "", func(s *saveRun) int { return s.do("MKCOL", n, "", nil) }}
}
func quiet(st saveStep) saveStep { st.kind = "quiet"; return st }

type saveOrder struct {
	steps []saveStep
	// undo is what the program does when it hears of a refusal.
	undo []saveStep
}

const doc = "report.docx"

var saveOrders = map[string]saveOrder{
	"Word": {
		[]saveStep{sLock(doc), sEmpty("n.tmp"), sLock("n.tmp"), sBody("n.tmp"), quiet(sTimes("n.tmp")), sUnlock("n.tmp"), sUnlock(doc),
			sMove(doc, "o.tmp", "F"), sMove("n.tmp", doc, "F"), quiet(sDelete("o.tmp"))},
		[]saveStep{sUnlock("n.tmp"), sUnlock(doc), sMove("o.tmp", doc, "F"), sDelete("n.tmp")},
	},
	"ReplaceFile": {
		[]saveStep{sLock(doc), sEmpty("n.tmp"), sLock("n.tmp"), sBody("n.tmp"), sUnlock("n.tmp"), sUnlock(doc),
			sLock("n.tmp"), sTimes("n.tmp"), sMove(doc, "o.bak", "F"), sMove("n.tmp", doc, "F"), quiet(sDelete("o.bak"))},
		[]saveStep{sMove("o.bak", doc, "F"), sUnlock("n.tmp"), sUnlock(doc), sDelete("n.tmp")},
	},
	"aside first": {
		[]saveStep{sMove(doc, "o.bak", "F"), sEmpty(doc), sLock(doc), sBody(doc), sUnlock(doc), quiet(sDelete("o.bak"))},
		[]saveStep{sDelete(doc), sUnlock(doc), sMove("o.bak", doc, "F")},
	},
	"aside, deleted, written": {
		[]saveStep{sMove(doc, "o.bak", "F"), sDelete("o.bak"), sBody(doc)},
		nil,
	},
	"deleted, renamed": {
		[]saveStep{sEmpty("n.tmp"), sLock("n.tmp"), sBody("n.tmp"), sUnlock("n.tmp"), sDelete(doc), sMove("n.tmp", doc, "F")},
		nil,
	},
	"cmd copy": {
		[]saveStep{sLock(doc), quiet(sTimes(doc)), sBody(doc), sUnlock(doc)},
		[]saveStep{sDelete(doc), sUnlock(doc)},
	},
	"in place": {
		[]saveStep{sLock(doc), sEmpty(doc), sBody(doc), quiet(sTimes(doc)), sUnlock(doc)},
		[]saveStep{sDelete(doc), sUnlock(doc)},
	},
	"LibreOffice": {
		[]saveStep{sLock(doc), sBody("lu1.tmp"), sUnlock(doc), sMove("lu1.tmp", doc, "T")},
		[]saveStep{sUnlock(doc), sDelete("lu1.tmp")},
	},
	"Finder, document": {
		[]saveStep{sFolder("sb"), sEmpty("sb/new"), sLock("sb/new"), sBody("sb/new"), sUnlock("sb/new"),
			sMove(doc, "sb/old", "F"), sMove("sb/new", doc, "F"), quiet(sDelete("sb"))},
		[]saveStep{sMove("sb/old", doc, "F"), sDelete("sb")},
	},
	"Finder, copy": {
		[]saveStep{sDelete(doc), sEmpty(doc), sLock(doc), sBody(doc), sUnlock(doc)},
		[]saveStep{sDelete(doc), sUnlock(doc)},
	},
}

// refusals are the ways one step is refused; each answers how to end it.
func (d *winDrive) refusals() map[string]func() (end func()) {
	ctx := context.Background()
	role, err := d.ha.store.CreatePermissionRule(ctx, &model.PermissionRule{
		Name: "Reader", Enabled: true, Permissions: []string{string(perm.AccessWebDAV), string(perm.FilesDownload)},
	})
	require.NoError(d.t, err)
	set := func(id int64) {
		require.NoError(d.t, d.ha.store.SetUserCustomRole(ctx, d.uid, id))
		perm.Invalidate()
	}
	rbac := func(on bool) {
		st, err := d.ha.store.GetStorage(ctx, d.st.ID)
		require.NoError(d.t, err)
		st.RBACEnabled = on
		require.NoError(d.t, d.ha.store.UpdateStorage(ctx, st))
	}
	require.NoError(d.t, d.q.AddUsage(ctx, d.uid, 1000))
	limit := func(n int64) { require.NoError(d.t, d.q.SetQuota(ctx, d.uid, n)) }
	return map[string]func() func(){
		"forbidden": func() func() { set(role.ID); return func() { set(0) } },
		// The storage is not even shown to them any more.
		"no grant": func() func() { rbac(true); return func() { rbac(false) } },
		// Stays full for the steps after it.
		"no room": func() func() { limit(1); return func() {} },
	}
}

// run is the save with the refusal at step at (-1: none).
func (s *saveRun) run(o saveOrder, at int, refuse func() func(), hears, undoes bool) {
	for i, st := range o.steps {
		end := func() {}
		if i == at {
			end = refuse()
		}
		status := st.do(s)
		end()
		if status < 400 || st.kind == "quiet" || (st.kind == "content" && !hears) {
			continue
		}
		// Refused in its first step, there is nothing to undo.
		if undoes && i > 0 {
			for _, u := range o.undo {
				u.do(s)
			}
		}
		return
	}
}

func TestARefusalAtAnyStep_LeavesAWholeDocumentAtItsName(t *testing.T) {
	for name, o := range saveOrders {
		t.Run(name, func(t *testing.T) {
			d := newWinDrive(t)
			refusals := d.refusals()
			n := 0
			save := func(at int, refuse func() func(), hears, undoes bool) string {
				n++
				s := &saveRun{d: d, dir: fmt.Sprintf("d%03d", n), held: map[string]map[string]string{}}
				require.NoError(t, d.q.SetQuota(context.Background(), d.uid, 0))
				require.Equal(t, 201, d.do("MKCOL", s.dir, "", nil))
				require.Equal(t, 201, d.do(http.MethodPut, s.dir+"/"+doc, oldReport, nil))
				s.run(o, at, refuse, hears, undoes)
				b, err := os.ReadFile(filepath.Join(d.root, s.dir, doc))
				if err != nil {
					return "(nothing)"
				}
				return string(b)
			}
			require.Equal(t, newReport, save(-1, nil, true, true), "the save with nothing refused")
			for i, st := range o.steps {
				for why, refuse := range refusals {
					for _, how := range []struct{ hears, undoes bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
						got := save(i, refuse, how.hears, how.undoes)
						assert.Contains(t, []string{oldReport, newReport}, got,
							"%q refused (%s), the program hears of the content's refusal: %v, undoes: %v", st.name, why, how.hears, how.undoes)
					}
				}
			}
		})
	}
}

// A refused save beside it, in its folder and in its middle, is none of a
// valid save's business: every step goes through, and so does going back.
func TestARefusedSave_DoesNotHoldBackAnotherDocument(t *testing.T) {
	refusedBeside := func(d *winDrive) {
		d.room(30)
		held, ok := d.create("big.docx")
		require.True(t, ok)
		require.Equal(t, http.StatusInsufficientStorage, d.do(http.MethodPut, "big.docx", newReport, held))
		d.unlock("big.docx", held)
	}
	t.Run("the new one lands", func(t *testing.T) {
		d := newWinDrive(t)
		require.Equal(t, 201, d.do(http.MethodPut, "n.tmp", "small", nil))
		require.Equal(t, 201, d.move(doc, "o.tmp"))
		refusedBeside(d)
		assert.Equal(t, 201, d.move("n.tmp", doc))
		b, _ := os.ReadFile(filepath.Join(d.root, doc))
		assert.Equal(t, "small", string(b))
	})
	t.Run("the old one goes back", func(t *testing.T) {
		d := newWinDrive(t)
		require.Equal(t, 201, d.move(doc, "o.tmp"))
		refusedBeside(d)
		assert.Equal(t, 201, d.move("o.tmp", doc))
		d.unharmed("rollback")
	})
}

// An empty file of a refused save may have another name; it still does not
// take a document's place from there.
func TestARefusedFile_RenamedIsStillNotADocument(t *testing.T) {
	d := newWinDrive(t)
	d.room(30)
	held, _ := d.create("a.tmp")
	require.Equal(t, 507, d.do(http.MethodPut, "a.tmp", newReport, held))
	d.unlock("a.tmp", held)
	assert.Equal(t, 201, d.move("a.tmp", "b.tmp"))
	assert.Equal(t, 507, d.do("MOVE", "b.tmp", "", map[string]string{"Destination": "/dav/depo/" + doc, "Overwrite": "T"}))
	assert.Equal(t, 507, d.do("COPY", "b.tmp", "", map[string]string{"Destination": "/dav/depo/" + doc, "Overwrite": "T"}))
	d.unharmed("onto it")
}

// Emptied on purpose after a refusal: an empty file like any other.
func TestAnEmptyFileMadeAfterARefusal_IsNotHeldBack(t *testing.T) {
	d := newWinDrive(t)
	require.Equal(t, 201, d.do(http.MethodPut, "new.txt", "", nil))
	d.room(30)
	require.Equal(t, 507, d.do(http.MethodPut, "new.txt", newReport, nil))
	require.Less(t, d.do(http.MethodPut, "new.txt", "", nil), 300)
	assert.Less(t, d.do("MOVE", "new.txt", "", map[string]string{"Destination": "/dav/depo/" + doc, "Overwrite": "T"}), 300)
}

// The document that is put back is the one the save took away: a person's own
// rename, long before, is not undone, and neither is a file somebody changed.
func TestADocumentIsPutBackForItsOwnSaveOnly(t *testing.T) {
	d := newWinDrive(t)
	now := time.Now()
	d.ha.h.traces.now = func() time.Time { return now }
	require.Equal(t, 201, d.move(doc, "last year.docx"))
	now = now.Add(time.Minute)
	d.room(30)
	held, _ := d.create(doc)
	require.Equal(t, 507, d.do(http.MethodPut, doc, newReport, held))
	assert.FileExists(t, filepath.Join(d.root, "last year.docx"))

	// Renamed by hand, a new one made on the name and closed; its next save,
	// refused, is another save.
	d = newWinDrive(t)
	require.Equal(t, 201, d.move(doc, "last year.docx"))
	held, _ = d.create(doc)
	d.unlock(doc, held)
	d.room(30)
	_, held = d.lock(doc)
	require.Equal(t, 507, d.do(http.MethodPut, doc, newReport, held))
	assert.FileExists(t, filepath.Join(d.root, "last year.docx"))
}

// The client hangs up in the middle of the content: the document it had
// emptied for it is back.
func TestAnUploadThatBreaksOff_LeavesTheDocumentThere(t *testing.T) {
	for name, emptied := range map[string]bool{"written over": false, "emptied first": true} {
		t.Run(name, func(t *testing.T) { breaksOff(t, emptied) })
	}
}

func breaksOff(t *testing.T, emptied bool) {
	d := newWinDrive(t)
	status, held := d.lock(doc)
	require.Equal(t, 200, status)
	if emptied {
		require.Less(t, d.do(http.MethodPut, doc, "", held), 300)
	}
	c, err := net.Dial("tcp", d.ha.srv.Listener.Addr().String())
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPut, d.ha.srv.URL+"/dav/depo/"+doc, nil)
	require.NoError(t, err)
	req.SetBasicAuth(permUser, permPass)
	fmt.Fprintf(c, "PUT /dav/depo/%s HTTP/1.1\r\nHost: x\r\nAuthorization: %s\r\nIf: %s\r\nContent-Length: 1000\r\n\r\nhalf of it",
		doc, req.Header.Get("Authorization"), held["If"])
	time.Sleep(200 * time.Millisecond)
	require.NoError(t, c.Close())
	time.Sleep(time.Second) // the server's turn: nothing says when it is done
	var got string
	for range 40 {
		b, _ := os.ReadFile(filepath.Join(d.root, doc))
		if got = string(b); got == oldReport {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.Equal(t, oldReport, got)
}

// What is remembered does not grow with what a client sends, and one person's
// refusals push nobody else's out.
func TestSaveTraces_AreBounded(t *testing.T) {
	now := time.Now()
	s := newSaveTraces()
	s.now = func() time.Time { return now }
	put := func(who saver, i int) {
		now = now.Add(time.Millisecond)
		s.change(who, fmt.Sprint("f", i), true, func(t *trace, _ time.Time) { t.refused = &refusedPut{status: 507} })
	}
	alice, bob := saver{1, 1}, saver{2, 1}
	put(alice, 0)
	for i := range 3 * tracesOfOne {
		put(bob, i)
	}
	assert.Len(t, s.m[bob], tracesOfOne)
	_, ok := s.get(alice, "f0")
	assert.True(t, ok, "somebody else's refusals pushed this one out")
	for u := range int64(tracesOfAll/tracesOfOne + 3) {
		for i := range tracesOfOne {
			put(saver{10 + u, 1}, i)
		}
	}
	total := 0
	for _, m := range s.m {
		total += len(m)
	}
	assert.Equal(t, total, s.all)
	assert.LessOrEqual(t, total, tracesOfAll)
}

func TestTheLockHeaderIsNotKept(t *testing.T) {
	d := newWinDrive(t)
	d.room(30)
	long := "(<" + strings.Repeat("a", 500_000) + ">)"
	require.Equal(t, 507, d.do(http.MethodPut, doc, newReport, map[string]string{"If": long}))
	tr, ok := d.ha.h.traces.get(saver{d.uid, d.st.ID}, doc)
	require.True(t, ok)
	assert.Equal(t, lockMarkOf(long), tr.refused.lock)
	assert.NotContains(t, fmt.Sprintf("%+v", *tr.refused), "aaaa")
}
