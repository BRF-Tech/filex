package mountfs

// Who is told that a document is being edited (lock.go), without a kernel.

import (
	"context"
	"io"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// desk is one more person at a computer of their own.
type desk struct {
	*FS
	told
	t *testing.T
	r *rig
}

func (r *rig) desk(name string, change func(*Config)) *desk {
	r.t.Helper()
	ctx := context.Background()
	u, err := r.store.CreateUser(ctx, strings.ToLower(name)+"@test.local", "x", model.RoleAdmin, "en", "UTC")
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.store.UpdateUserDisplayName(ctx, u.ID, name); err != nil {
		r.t.Fatal(err)
	}
	return r.deskOf(name, testutil.NewAPIToken(r.t, r.store, u.ID, "read,write,delete"), change)
}

// deskOf is one more computer of somebody who has a token.
func (r *rig) deskOf(name, token string, change func(*Config)) *desk {
	d := &desk{t: r.t, r: r}
	d.FS = r.fs(func(c *Config) {
		e2etest.Conn(c.Client).Token = token
		c.Locks, c.Computer, c.Device = LocksDocuments, strings.ToUpper(name)+"-PC", name
		d.told.to(c)
		if change != nil {
			change(c)
		}
	})
	return d
}

func (d *desk) edits(name string) *File {
	d.t.Helper()
	return open(d.t, d.FS, name, os.O_RDWR)
}

// refused asserts that name opens for reading only.
func (d *desk) refused(name string) {
	d.t.Helper()
	h, err := d.OpenFile(bg, "/"+name, os.O_RDWR)
	if err == nil {
		_ = h.Close(bg)
	}
	if Classify(err) != ErrDenied {
		d.t.Errorf("%s opened for writing: %v", name, err)
	}
	h, err = d.OpenFile(bg, "/"+name, os.O_RDONLY)
	if err != nil {
		d.t.Errorf("%s opened for reading: %v", name, err)
		return
	}
	_ = h.Close(bg)
}

// passes is d more on the clock, and a look at the open files.
func (d *desk) passes(more time.Duration) {
	d.locks.mu.Lock()
	d.locks.ahead += more
	d.locks.mu.Unlock()
	d.locks.tick(bg)
}

func (d *desk) says(want string) {
	d.t.Helper()
	if !slices.ContainsFunc(d.all(), func(s string) bool { return strings.Contains(s, want) }) {
		d.t.Errorf("said %q, want %q", d.all(), want)
	}
}

// editor is who the server says is editing name; "" for nobody.
func (r *rig) editor(name string) string {
	r.t.Helper()
	who, err := r.program().FileLockOn(bg, "docs://"+name)
	if err != nil {
		r.t.Fatal(err)
	}
	if who == nil {
		return ""
	}
	return who.Name
}

func (r *rig) edited(name, want string) {
	r.t.Helper()
	if got := r.editor(name); got != want {
		r.t.Errorf("%s is edited by %q, want %q", name, got, want)
	}
}

func closes(t *testing.T, h *File) {
	t.Helper()
	if err := h.Close(bg); err != nil {
		t.Fatal(err)
	}
}

// The server says how long a lock outlives the last program that had the
// document open; one that says nothing, or less than a save takes, is not
// taken at its word.
func TestLock_IsGivenBackWhenTheServerSays(t *testing.T) {
	for _, c := range []struct {
		says int
		want time.Duration
	}{{90, 90 * time.Second}, {1, lockLingerMin}, {0, lockLinger}} {
		r := rigOf(t, mountrig.Options{Config: func(cfg *config.Config) { cfg.FileLocksReleaseSeconds = c.says }})
		r.save("plan.docx", v1)
		ada := r.desk("Ada", nil)
		closes(t, ada.edits("plan.docx"))
		ada.passes(0)
		ada.passes(c.want - 2*time.Second)
		r.edited("plan.docx", "Ada")
		ada.passes(3 * time.Second)
		r.edited("plan.docx", "")
	}
}

func TestLock_TheSecondPersonOpensTheDocumentForReading(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada, bora := r.desk("Ada", nil), r.desk("Bora", nil)
	h := ada.edits("plan.docx")
	r.edited("plan.docx", "Ada")
	bora.refused("plan.docx")
	bora.refused("plan.docx")
	bora.says("/plan.docx: Ada has been editing it since ")
	if n := len(bora.all()); n != 1 {
		t.Errorf("said %d times: %q", n, bora.all())
	}

	again := ada.edits("plan.docx") // a second program on the same computer
	closes(t, again)
	ada.passes(0)
	ada.passes(10 * lockLinger)
	r.edited("plan.docx", "Ada") // one of them has it open still
	closes(t, h)
	ada.passes(0)
	ada.passes(lockLinger - 10*time.Second)
	r.edited("plan.docx", "Ada")
	ada.passes(11 * time.Second)
	r.edited("plan.docx", "")
	closes(t, bora.edits("plan.docx"))
	r.edited("plan.docx", "Bora")
}

func TestLock_WhatIsReadOrIsNoDocumentAsksNothing(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	r.save("server.log", v1)
	ada := r.desk("Ada", nil)
	asked := r.asked(func() {
		_ = ada.edits("server.log") // open to the end
		closes(t, open(t, ada.FS, "plan.docx", os.O_RDONLY))
		for _, name := range []string{"~$plan.docx", "new.docx"} {
			h, err := ada.CreateFile(bg, "/"+name, os.O_RDWR)
			if err != nil {
				t.Fatal(err)
			}
			ada.passes(0)
			closes(t, h)
			ada.passes(0)
		}
	})
	for _, line := range asked {
		if strings.Contains(line, "/api/files/locks") {
			t.Errorf("asked %q", line)
		}
	}
}

func TestLock_ANewDocumentIsLockedWhenItStaysOpen(t *testing.T) {
	r := newRig(t)
	ada := r.desk("Ada", nil)
	h, err := ada.CreateFile(bg, "/new.docx", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	ada.passes(lockNewAfter + time.Second)
	r.edited("new.docx", "Ada")
	closes(t, h)
}

// The lock stays with the document's name through every step of a save that
// replaces it, and is never on the names the program uses meanwhile.
func TestLock_ASaveThatReplacesTheDocumentKeepsIt(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada, bora := r.desk("Ada", nil), r.desk("Bora", nil)
	w := runs(t, ada.FS, word)
	h, err := ada.OpenFile(w.ctx, "/plan.docx", os.O_RDWR)
	w.must(err)
	_, err = rest(h)
	w.must(err)
	w.makes("fresh.docx", v2)
	w.must(ada.Rename(bg, "/plan.docx", "/aside.docx"))
	ada.passes(0)
	ada.passes(lockLinger + 10*time.Second)
	ada.passes(lockLinger)
	r.edited("plan.docx", "Ada")
	r.edited("aside.docx", "")
	bora.refusedToReplace("plan.docx")
	w.must(ada.Rename(bg, "/fresh.docx", "/plan.docx"))
	w.must(h.Close(bg))
	w.must(ada.Remove(bg, "/aside.docx"))
	h = ada.edits("plan.docx")
	ada.passes(10 * lockLinger)
	r.edited("plan.docx", "Ada")
	r.kept("plan.docx", v2, "")
	closes(t, h)
	ada.passes(0)
	ada.passes(lockLinger + time.Second)
	r.edited("plan.docx", "")
	if said := ada.all(); len(said) != 0 {
		t.Errorf("said %q", said)
	}
}

// refusedToReplace: a new file of d's does not take the name.
func (d *desk) refusedToReplace(name string) {
	d.t.Helper()
	h, err := d.CreateFile(bg, "/theirs.tmp", os.O_RDWR)
	if err != nil {
		d.t.Fatal(err)
	}
	write(d.t, h, v3, 0)
	closes(d.t, h)
	if err := d.Rename(bg, "/theirs.tmp", "/"+name); Classify(err) != ErrDenied {
		d.t.Errorf("%s replaced: %v", name, err)
	}
	if err := d.Remove(bg, "/theirs.tmp"); err != nil {
		d.t.Fatal(err)
	}
}

// A new copy that takes minutes to upload is still that save.
func TestLock_ASlowUploadKeepsIt(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada := r.desk("Ada", nil)
	w := runs(t, ada.FS, word)
	doc, err := ada.OpenFile(w.ctx, "/plan.docx", os.O_RDWR)
	w.must(err)
	_, err = rest(doc)
	w.must(err)
	fresh, err := ada.CreateFile(w.ctx, "/fresh.tmp", os.O_RDWR)
	w.must(err)
	write(t, fresh, v2, 0)
	w.must(ada.Rename(bg, "/plan.docx", "/aside.tmp"))
	w.must(doc.Close(bg))

	arrived, goes := make(chan struct{}), make(chan struct{})
	r.sees(func(req *http.Request) {
		if isUpload(req) {
			close(arrived)
			<-goes
		}
	})
	done := make(chan error, 1)
	go func() { done <- fresh.Close(bg) }()
	<-arrived
	ada.passes(0)
	ada.passes(replaceWindow + time.Second)
	ada.passes(lockLinger + time.Second)
	r.edited("plan.docx", "Ada")
	r.sees(nil)
	close(goes)
	w.must(<-done)
}

func TestLock_ARealRenameGivesTheOldNameBack(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada := r.desk("Ada", nil)
	h := ada.edits("plan.docx")
	if _, err := rest(h); err != nil {
		t.Fatal(err)
	}
	if err := ada.Rename(bg, "/plan.docx", "/final.docx"); err != nil {
		t.Fatal(err)
	}
	ada.passes(0)
	r.edited("plan.docx", "Ada")
	ada.passes(replaceWindow + time.Second)
	r.edited("final.docx", "Ada")
	ada.passes(lockLinger + time.Second)
	r.edited("plan.docx", "")
	closes(t, h)
}

// PowerPoint closes the document once it is loaded, and keeps `~$` open.
func TestLock_TheOwnerFileKeepsIt(t *testing.T) {
	r := newRig(t)
	r.save("plan.pptx", v1)
	ada := r.desk("Ada", nil)
	closes(t, ada.edits("plan.pptx"))
	owner, err := ada.CreateFile(bg, "/~$plan.pptx", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, owner, "Ada", 0)
	ada.passes(0)
	ada.passes(10 * lockLinger)
	ada.passes(10 * lockLinger)
	r.edited("plan.pptx", "Ada")
	closes(t, owner)
	ada.passes(0)
	ada.passes(lockLinger + time.Second)
	r.edited("plan.pptx", "")

	for _, c := range []struct {
		owner, doc string
		want       bool
	}{
		{"/~$plan.docx", "/plan.docx", true},
		{"/~$arterly.docx", "/quarterly.docx", true},
		{"/~$uarterly.docx", "/quarterly.docx", true},
		{"/~$plan.docx", "/my plan.docx", false},
		{"/~$plan.docx", "/a/plan.docx", false},
		{"/~$", "/a", false},
	} {
		if got := (usage{owners: []string{c.owner}}).owned(c.doc); got != c.want {
			t.Errorf("%s of %s = %v", c.owner, c.doc, got)
		}
	}
}

func TestLock_SomebodyElsesDocumentIsNotRenamedReplacedOrDeleted(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada, bora := r.desk("Ada", nil), r.desk("Bora", nil)
	h := ada.edits("plan.docx")
	if err := bora.Remove(bg, "/plan.docx"); Classify(err) != ErrDenied {
		t.Errorf("deleted: %v", err)
	}
	bora.says("so it was not deleted")
	if err := bora.Rename(bg, "/plan.docx", "/mine.docx"); Classify(err) != ErrDenied {
		t.Errorf("renamed: %v", err)
	}
	bora.says("so it was not renamed")
	bora.refusedToReplace("plan.docx")
	bora.says("so it was not replaced")
	r.kept("plan.docx", v1, "")

	// Ada herself may.
	closes(t, h)
	if err := ada.Remove(bg, "/plan.docx"); err != nil {
		t.Error(err)
	}
}

// One person at two computers is told apart by the computer - and a mount that
// was killed does not lock its owner out of their own document.
func TestLock_OnesOwnOtherComputer(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	first := r.deskOf("desk", r.token, nil)
	_ = first.edits("plan.docx")

	laptop := r.deskOf("laptop", r.token, nil)
	laptop.refused("plan.docx")
	laptop.says("you have it open for editing on DESK-PC")

	restarted := r.deskOf("desk", r.token, nil)
	h := restarted.edits("plan.docx")
	closes(t, h)
	if said := restarted.all(); len(said) != 0 {
		t.Errorf("said %q", said)
	}

	// Another computer that has the same name.
	twin := r.deskOf("desk", r.token, func(c *Config) { c.Device = "another" })
	twin.refused("plan.docx")
}

// The clock is set back while a document is open: it is renewed all the same,
// and given back after.
func TestLock_AClockThatIsSetBack(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada := r.desk("Ada", nil)
	h := ada.edits("plan.docx")
	ada.passes(0)
	renewals := func(fn func()) int {
		n := 0
		for _, line := range r.asked(fn) {
			if strings.Contains(line, "/api/files/locks/renew") {
				n++
			}
		}
		return n
	}
	if n := renewals(func() { ada.passes(-3 * time.Hour) }); n != 1 {
		t.Errorf("renewed %d times when the clock was set back", n)
	}
	if n := renewals(func() { ada.passes(time.Second) }); n != 0 {
		t.Errorf("renewed %d times a second later", n)
	}
	if n := renewals(func() { ada.passes(lockRenew) }); n != 1 {
		t.Errorf("renewed %d times a minute later", n)
	}
	closes(t, h)
	ada.passes(0)
	ada.passes(-time.Hour)
	ada.passes(lockLinger + time.Second)
	r.edited("plan.docx", "")

	h, err := ada.CreateFile(bg, "/new.docx", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	ada.passes(-time.Hour)
	r.edited("new.docx", "Ada")
	closes(t, h)
}

// One answer of a server without locks is not for good, and what was held is
// held again.
func TestLock_AServerThatHasNoneForAWhile(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	r.save("late.docx", v1)
	var none atomic.Bool
	ada := r.desk("Ada", func(cfg *Config) {
		faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
			if isLock(req) && none.Load() {
				return answer(req, 404, "404 page not found\n"), nil
			}
			return next.RoundTrip(req)
		}).on(cfg.Client)
	})
	plan := ada.edits("plan.docx")
	ada.passes(0)
	none.Store(true)
	ada.passes(lockRenew + time.Second)
	ada.says("does not keep track")
	late := ada.edits("late.docx")
	asked := r.asked(func() { ada.passes(lockOffFor / 2) })
	if len(asked) != 0 {
		t.Errorf("asked %q", asked)
	}
	ada.passes(lockOffFor) // still none
	none.Store(false)
	ada.passes(lockOffFor + time.Second)
	r.edited("plan.docx", "Ada")
	r.edited("late.docx", "Ada")
	if said := ada.all(); len(said) != 1 {
		t.Errorf("said %q", said)
	}
	closes(t, plan)
	closes(t, late)
}

// A server that had them back in between: that they are gone again is said again.
func TestLock_NoneAgainIsSaidAgain(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	var none atomic.Bool
	ada := r.desk("Ada", func(cfg *Config) {
		faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
			if isLock(req) && none.Load() {
				return answer(req, 404, "404 page not found\n"), nil
			}
			return next.RoundTrip(req)
		}).on(cfg.Client)
	})
	h := ada.edits("plan.docx")
	ada.passes(0)
	for i := range 2 {
		none.Store(true)
		ada.passes(lockRenew + time.Second)
		if said := ada.all(); len(said) != i+1 {
			t.Errorf("round %d: said %q", i, said)
		}
		none.Store(false)
		ada.passes(lockOffFor + time.Second) // renewed: nothing is taken anew
	}
	closes(t, h)
}

// Open here without a lock because somebody else had it: once they are done it
// is taken, and nothing more is said meanwhile.
func TestLock_ItIsAskedForAgain(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada, bora := r.desk("Ada", nil), r.desk("Bora", nil)
	h := ada.edits("plan.docx")
	ada.locks.mu.Lock()
	token := ada.locks.held["/plan.docx"].token
	delete(ada.locks.held, "/plan.docx")
	ada.locks.mu.Unlock()
	if err := ada.cfg.Client.ReleaseFileLocks(bg, []string{token}); err != nil {
		t.Fatal(err)
	}
	theirs := bora.edits("plan.docx")
	for range 4 {
		ada.passes(lockAgain + time.Second)
	}
	ada.says("Bora has been editing it")
	if said := ada.all(); len(said) != 1 {
		t.Errorf("said %q", said)
	}
	closes(t, theirs)
	bora.passes(0)
	bora.passes(lockLinger + time.Second)
	ada.passes(lockAgain + time.Second)
	r.edited("plan.docx", "Ada")
	closes(t, h)
}

func TestNoticesCarryNoTerminalCodes(t *testing.T) {
	r := newRig(t)
	var said []string
	f := r.fs(func(c *Config) { c.Notice = func(m Notice) { said = append(said, m.Text) } })
	f.notice("Ay\x1b[2Jşe\r\n\u202egnp.exe\u009b has it")
	if want := []string{"Ay[2Jşegnp.exe has it"}; !slices.Equal(said, want) {
		t.Errorf("said %q", said)
	}
}

func answer(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: req,
		Header: http.Header{"Content-Type": {"application/json"}},
	}
}

func isLock(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/api/files/locks") }

// A server that cannot lock changes nothing but that nobody is told.
func TestLock_AServerThatCannotSay(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		body   string
		// off: it is not asked again.
		off  bool
		says string
	}{
		{"an older one", 404, "404 page not found\n", true, "does not keep track"},
		{"an older one, other method", 405, "", true, "does not keep track"},
		{"an older one that answers its page", 200, "<!doctype html>", true, "does not keep track"},
		{"switched off", 501, `{"error":"file_locks_off"}`, true, "does not keep track"},
		{"its table is away", 503, `{"error":"file_locks_unavailable"}`, false, "could not be asked"},
		{"a proxy in between", 502, "bad gateway", false, "could not be asked"},
		{"no answer", 0, "", false, "could not be asked"},
		{"too many", 429, `{"error":"too_many_file_locks","message":"Too many."}`, false, "Too many."},
		{"not for this account", 403, `{"error":"insufficient permission"}`, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.save("one.docx", v1)
			r.save("two.docx", v1)
			n := 0
			ada := r.desk("Ada", func(cfg *Config) {
				faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
					if !isLock(req) {
						return next.RoundTrip(req)
					}
					n++
					if c.status == 0 {
						return nil, io.ErrUnexpectedEOF
					}
					return answer(req, c.status, c.body), nil
				}).on(cfg.Client)
			})
			one, two := ada.edits("one.docx"), ada.edits("two.docx")
			ada.passes(0)
			write(t, one, "ONE", 0)
			closes(t, one)
			closes(t, two)
			same(t, "saved", r.onServer("one.docx"), "ONE"+v1[3:])
			if want := map[bool]int{true: 1, false: 2}[c.off]; n != want {
				t.Errorf("asked %d times, want %d", n, want)
			}
			said := ada.all()
			switch {
			case c.says == "" && len(said) != 0:
				t.Errorf("said %q", said)
			case c.says != "" && (len(said) != 1 || !strings.Contains(said[0], c.says)):
				t.Errorf("said %q, want once %q", said, c.says)
			}
		})
	}
}

// A lock that is gone refuses no save, and the document stays open for writing.
func TestLock_LosingIt(t *testing.T) {
	for _, c := range []struct {
		name, answer, says string
		takes              int // what somebody removed is not asked for again
	}{
		{"removed", `"lost":"broken","by":"Bora"`, "Bora removed your lock", 1},
		{"taken meanwhile", `"lost":"taken","by":"Bora"`, "Bora is editing it now", 2},
		{"by somebody unnamed", `"lost":"taken"`, "somebody is editing it now", 2},
		{"no right to it any more", `"lost":"denied"`, "may no longer change", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			takes := 0
			ada := r.desk("Ada", func(cfg *Config) {
				faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
					switch req.URL.Path {
					case "/api/files/locks":
						takes++
						return answer(req, 200, `{"token":"t1","renew_seconds":60,"lease_seconds":180}`), nil
					case "/api/files/locks/renew":
						return answer(req, 200, `{"locks":[{"token":"t1",`+c.answer+`}]}`), nil
					}
					return next.RoundTrip(req)
				}).on(cfg.Client)
			})
			h := ada.edits("plan.docx")
			ada.passes(40 * time.Second)
			if said := ada.all(); len(said) != 0 {
				t.Errorf("before the renewal: %q", said)
			}
			ada.passes(21 * time.Second)
			ada.says(c.says)
			ada.passes(time.Hour)
			write(t, h, "TWO", 0)
			closes(t, h)
			closes(t, ada.edits("plan.docx"))
			same(t, "saved", r.onServer("plan.docx"), "TWO"+v1[3:])
			if takes != c.takes {
				t.Errorf("took it %d times", takes)
			}
		})
	}
}

// The computer slept past the lease: the lock is taken again without a word,
// unless somebody has it by then.
func TestLock_AfterASleep(t *testing.T) {
	for _, taken := range []bool{false, true} {
		r := newRig(t)
		r.save("plan.docx", v1)
		slept := false
		ada := r.desk("Ada", func(cfg *Config) {
			faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
				if slept && req.URL.Path == "/api/files/locks/renew" {
					b, _ := io.ReadAll(req.Body)
					token := strings.Split(string(b), `"`)[3]
					return answer(req, 200, `{"locks":[{"token":"`+token+`","lost":"expired"}]}`), nil
				}
				return next.RoundTrip(req)
			}).on(cfg.Client)
		})
		bora := r.desk("Bora", nil)
		h := ada.edits("plan.docx")
		// What the end of the lease does at the server.
		ada.locks.mu.Lock()
		token := ada.locks.held["/plan.docx"].token
		ada.locks.mu.Unlock()
		if err := ada.cfg.Client.ReleaseFileLocks(bg, []string{token}); err != nil {
			t.Fatal(err)
		}
		slept = true
		if taken {
			_ = bora.edits("plan.docx")
		}
		ada.passes(2 * time.Hour)
		if taken {
			r.edited("plan.docx", "Bora")
			ada.says("Bora has been editing it")
			ada.says("both versions are kept")
		} else {
			r.edited("plan.docx", "Ada")
			if said := ada.all(); len(said) != 0 {
				t.Errorf("said %q", said)
			}
		}
		closes(t, h)
	}
}

func TestLock_TheyAreGivenBackAtTheEnd(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	ada := r.desk("Ada", nil)
	_ = ada.edits("plan.docx")
	ctx, stop := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { defer close(done); ada.KeepLocks(ctx) }()
	stop()
	<-done
	r.edited("plan.docx", "")
}

func TestLockMode(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		flag string
		want map[string]bool
	}{
		{"documents", map[string]bool{"/Plan.DOCX": true, "/a/b.ods": true, "/a.txt": false, "/~$a.docx": false, "/.~lock.a.odt#": false, "/": false}},
		{"all", map[string]bool{"/a.docx": true, "/a.txt": true, "/Makefile": true, "/~WRL01.tmp": false, "/x.tmp": false}},
		{"off", map[string]bool{"/a.docx": false}},
	} {
		mode, err := ParseLockMode(c.flag)
		if err != nil {
			t.Fatal(err)
		}
		f := r.fs(func(cfg *Config) { cfg.Locks = mode })
		looks := r.fs(func(cfg *Config) { cfg.Locks, cfg.ReadOnly = mode, true })
		for p, want := range c.want {
			if got := f.locks.covers(path.Clean(p)); got != want {
				t.Errorf("--locks %s, %s: %v", c.flag, p, got)
			}
			if looks.locks.covers(p) {
				t.Errorf("--locks %s, %s: on a read-only mount", c.flag, p)
			}
		}
	}
	if _, err := ParseLockMode("some"); err == nil {
		t.Error("--locks some was accepted")
	}
}

func TestLock_WhoIsEditing(t *testing.T) {
	long := time.Date(2026, 1, 2, 15, 4, 0, 0, time.Local)
	for _, c := range []struct {
		h    cliclient.FileLockHolder
		want string
	}{
		{cliclient.FileLockHolder{Name: "Ada", Since: long}, "Ada has been editing it since 2026-01-02 15:04"},
		{cliclient.FileLockHolder{}, "somebody has been editing it"},
		{cliclient.FileLockHolder{Name: "Ada", Mine: true}, "you have it open for editing somewhere else"},
	} {
		if got := editing(c.h); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
