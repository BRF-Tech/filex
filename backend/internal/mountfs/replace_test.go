package mountfs

// Which version a program's save was made from (replace.go), without a kernel:
// several programs on one mount, and everything that must not be taken for
// somebody else's save.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// program is one program on a mount.
type program struct {
	t   *testing.T
	f   *FS
	ctx context.Context
}

func runs(t *testing.T, f *FS, pid int) *program {
	return &program{t: t, f: f, ctx: asProcess(bg, pid)}
}

func (p *program) must(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

// reads opens the file, reads it to its end and answers the open file.
func (p *program) reads(name string) (*File, string) {
	p.t.Helper()
	h, err := p.f.OpenFile(p.ctx, "/"+name, os.O_RDONLY)
	p.must(err)
	s, err := rest(h)
	p.must(err)
	return h, s
}

func (p *program) looks(name string) string {
	p.t.Helper()
	h, s := p.reads(name)
	p.must(h.Close(bg))
	return s
}

// sees asks for the file's metadata, as the system does before a rename.
func (p *program) sees(name string) {
	p.t.Helper()
	_, err := p.f.Stat(p.ctx, "/"+name)
	p.must(err)
}

func (p *program) makes(name, content string) {
	p.t.Helper()
	h, err := p.f.CreateFile(p.ctx, "/"+name, os.O_RDWR)
	p.must(err)
	write(p.t, h, content, 0)
	p.must(h.Close(bg))
}

// puts is the part of a save after the new file is written.
func (p *program) puts(fresh, doc string) {
	p.t.Helper()
	p.must(p.f.Rename(bg, "/"+doc, "/old.tmp"))
	p.must(p.f.Rename(bg, "/"+fresh, "/"+doc))
	p.must(p.f.Remove(bg, "/old.tmp"))
}

func (p *program) saves(doc, content string) {
	p.t.Helper()
	p.makes("new.tmp", content)
	p.puts("new.tmp", doc)
}

const (
	word     = 100
	explorer = 200
)

// kept asserts that doc is what is under its name, and other is beside it; an
// empty other, that nothing is.
func (r *rig) kept(name, doc, other string) {
	r.t.Helper()
	same(r.t, name, r.onServer(name), doc)
	if other == "" {
		if n := r.names(); !slices.Equal(n, []string{name}) {
			r.t.Errorf("on the server: %v", n)
		}
		return
	}
	copied := beside(r.t, r, name)
	ext := filepath.Ext(name)
	if !strings.HasPrefix(copied, strings.TrimSuffix(name, ext)+" (conflict ") || !strings.HasSuffix(copied, ")"+ext) {
		r.t.Errorf("the other version is called %q", copied)
	}
	same(r.t, copied, r.onServer(copied), other)
}

var (
	v1 = pattern("one", 5000)
	v2 = pattern("two", 5100)
	v3 = pattern("three", 5200)
)

func TestReplace_WhatAProgramKnewIsWhatItRead(t *testing.T) {
	for _, c := range []struct {
		name  string
		do    func(t *testing.T, r *rig, w, e *program)
		other string
	}{
		{"the document is closed, and another program has seen the new one", func(t *testing.T, r *rig, w, e *program) {
			w.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			same(t, "the preview", e.looks("plan.docx"), v2)
			w.saves("plan.docx", v3)
		}, v2},
		{"the document is open, and the program itself looks at the new one", func(t *testing.T, r *rig, w, _ *program) {
			h, _ := w.reads("plan.docx")
			later()
			r.save("plan.docx", v2)
			same(t, "the second look", w.looks("plan.docx"), v2)
			w.makes("new.tmp", v3)
			w.must(h.Close(bg))
			w.puts("new.tmp", "plan.docx")
		}, v2},
		{"the new file was written before the program looked", func(t *testing.T, r *rig, w, _ *program) {
			w.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			w.makes("new.tmp", v3)
			same(t, "the look", w.looks("plan.docx"), v2)
			w.puts("new.tmp", "plan.docx")
		}, v2},
		{"opened and closed without being read", func(t *testing.T, r *rig, w, _ *program) {
			w.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			w.makes("new.tmp", v3)
			h, err := w.f.OpenFile(w.ctx, "/plan.docx", os.O_RDONLY) // as a rename does on Windows
			w.must(err)
			w.must(h.Close(bg))
			w.puts("new.tmp", "plan.docx")
		}, v2},
		{"closed, and opened again with the new version", func(t *testing.T, r *rig, w, _ *program) {
			w.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			same(t, "opened again", w.looks("plan.docx"), v2)
			w.saves("plan.docx", v3)
		}, ""},
		{"never opened: a download over it", func(t *testing.T, r *rig, w, e *program) {
			e.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			w.saves("plan.docx", v3)
		}, ""},
		{"saved in place before", func(t *testing.T, _ *rig, w, _ *program) {
			h, err := w.f.OpenFile(w.ctx, "/plan.docx", os.O_RDWR)
			w.must(err)
			_, err = rest(h)
			w.must(err)
			write(t, h, "HEAD", 0)
			w.must(h.Close(bg))
			w.saves("plan.docx", v3)
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			f := r.fs(nil)
			c.do(t, r, runs(t, f, word), runs(t, f, explorer))
			r.kept("plan.docx", v3, c.other)
		})
	}
}

// A document made here is known to the program that made it, whichever way.
func TestReplace_ADocumentMadeHere(t *testing.T) {
	r := newRig(t)
	w := runs(t, r.fs(nil), word)
	w.makes("plan.docx", v1)
	w.saves("plan.docx", v2)
	w.saves("plan.docx", v1)
	r.kept("plan.docx", v1, "")
	later()
	r.save("plan.docx", v2)
	w.saves("plan.docx", v3)
	r.kept("plan.docx", v3, v2)
}

func TestReplace_TheSameBytesAreNoConflict(t *testing.T) {
	t.Run("dated anew", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		w := runs(t, r.fs(nil), word)
		w.looks("plan.docx")
		now := time.Now().Add(5 * time.Second)
		if err := os.Chtimes(r.disk("plan.docx"), now, now); err != nil {
			t.Fatal(err)
		}
		w.saves("plan.docx", v3)
		r.kept("plan.docx", v3, "")
	})
	t.Run("what is being saved is there already", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		w := runs(t, r.fs(nil), word)
		w.looks("plan.docx")
		later()
		r.save("plan.docx", v3)
		w.saves("plan.docx", v3)
		r.kept("plan.docx", v3, "")
	})
	t.Run("the same length is not the same bytes", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		w := runs(t, r.fs(func(c *Config) { c.BlockSize = 1000 }), word)
		w.looks("plan.docx")
		later()
		theirs := v1[:4500] + "THEIRS" + v1[4506:]
		r.save("plan.docx", theirs)
		w.saves("plan.docx", v3)
		r.kept("plan.docx", v3, theirs)
	})
}

// What a save costs when nobody else has touched the document.
func TestReplace_Costs(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	w.saves("plan.docx", v2)
	asked := r.asked(func() { w.saves("plan.docx", v3) })
	t.Logf("%d requests: %s", len(asked), strings.Join(asked, "; "))
	versions := 0
	for _, q := range asked {
		if strings.HasSuffix(q, "bytes=-1") {
			versions++
		} else if strings.Contains(q, "bytes=") && !r.e2e.OnlyHeader(q) {
			t.Errorf("the document was read: %s", q)
		}
	}
	if versions > 4 {
		t.Errorf("%d questions about versions", versions)
	}
	// The upload, two renames and a delete, each with what has to be known for
	// it. A rename asked whether its new name was a folder first (GitHub #216).
	if len(asked) > 6 {
		t.Errorf("a save cost %d requests", len(asked))
	}
}

// An object store dates a renamed file anew, in whole seconds. It names the
// bytes as well, so the document is not read again to know them: a save of a
// large one cost a download of it.
func TestReplace_CostsOnAnObjectStore(t *testing.T) {
	r := newObjectRig(t)
	r.save("plan.docx", v1)
	f := r.fs(nil)
	w := runs(t, f, word)
	w.looks("plan.docx")
	if v, err := r.program().Version(bg, "docs://plan.docx"); err != nil || v.Content == "" {
		t.Fatalf("the server does not name the bytes: %+v, %v", v, err)
	}
	reads := func(what string, fn func()) {
		t.Helper()
		for _, q := range r.asked(fn) {
			if strings.Contains(q, "bytes=") && !strings.HasSuffix(q, "bytes=-1") && !r.e2e.OnlyHeader(q) {
				t.Errorf("%s: the document was read: %s", what, q)
			}
		}
	}
	reads("the first save", func() { w.saves("plan.docx", v2) })
	reads("the next one", func() { w.saves("plan.docx", v3) })
	r.kept("plan.docx", v3, "")
	// Renamed there and back by somebody else: another date, the same bytes.
	c := r.program()
	w.looks("plan.docx")
	for _, name := range [][2]string{{"plan.docx", "aside.docx"}, {"aside.docx", "plan.docx"}} {
		if _, err := c.MoveIf(bg, "docs://"+name[0], "docs://"+name[1], ""); err != nil {
			t.Fatal(err)
		}
	}
	reads("after it was dated anew", func() { w.saves("plan.docx", v1) })
	r.kept("plan.docx", v1, "")
	// And somebody else's save of the same length, in the same second, is one.
	w.looks("plan.docx")
	theirs := pattern("ONE", len(v1))
	r.save("plan.docx", theirs)
	w.saves("plan.docx", v2)
	r.kept("plan.docx", v2, theirs)
}

// Somebody saves between the question and the rename.
func TestReplace_ASaveBetweenTheQuestionAndTheRename(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	w.makes("new.tmp", v3)
	raced := false
	r.sees(func(req *http.Request) {
		if req.URL.Query().Get("action") == "rename" && !raced {
			raced = true
			later()
			r.save("plan.docx", v2)
		}
	})
	w.puts("new.tmp", "plan.docx")
	if !raced {
		t.Fatal("nobody saved in between")
	}
	r.kept("plan.docx", v3, v2)
}

// older makes the server one that does not know the condition on a rename, and
// with dates one from before 0.72, which names no versions either.
func older(c *FS, dates bool) *FS {
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		req = readsTheBytes(req)
		rename := req.URL.Query().Get("action") == "rename"
		if rename {
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			delete(body, "expect")
			b, _ := json.Marshal(body)
			req = req.Clone(req.Context())
			req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		}
		resp, err := next.RoundTrip(req)
		if err == nil && (rename || !dates) {
			resp.Header.Del("X-Filex-Version")
		}
		return resp, err
	}).on(c.cfg.Client)
	return c
}

// once runs fn at the first request of that kind, before (or after) the server
// has answered it.
func once(c *FS, of func(*http.Request) bool, after bool, fn func()) (done *bool) {
	done = new(bool)
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		mine := !*done && of(req)
		*done = *done || mine
		if mine && !after {
			fn()
		}
		resp, err := next.RoundTrip(req)
		if mine && after {
			fn()
		}
		return resp, err
	}).on(c.cfg.Client)
	return done
}

// slowly makes the next upload take that long to arrive, as over a slow line:
// the server has its beginning at once. began is told then.
func slowly(c *FS, long time.Duration, began func()) {
	first := true
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		if first && isUpload(req) {
			first = false
			body := req.Body
			req = req.Clone(req.Context())
			// More than the transport keeps back before it sends (4 KiB).
			req.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(io.LimitReader(body, 5000), pause(func() { began(); time.Sleep(long) }), body), body}
		}
		return next.RoundTrip(req)
	}).on(c.cfg.Client)
}

// pause is an empty reader that takes its time.
type pause func()

func (p pause) Read([]byte) (int, error) { p(); return 0, io.EOF }

func isRename(req *http.Request) bool { return req.URL.Query().Get("action") == "rename" }

func isMove(req *http.Request) bool { return strings.HasSuffix(req.URL.Path, "/api/files/move") }

// Nobody looked whether it was the version asked about that was renamed: an
// older server, or a document that goes to another folder. What was taken away
// is asked for then, and not assumed.
func TestReplace_NobodyLookedWhatWasRenamed(t *testing.T) {
	for _, c := range []struct {
		name  string
		older bool
		aside string
		of    func(*http.Request) bool
	}{
		{"an older server", true, "old.tmp", isRename},
		{"another folder", false, "sub/old.tmp", isMove},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			f := r.fs(nil)
			w := runs(t, f, word)
			w.must(f.Mkdir(bg, "/sub"))
			w.looks("plan.docx")
			w.makes("new.tmp", v3)
			if c.older {
				older(f, true)
			}
			raced := once(f, c.of, false, func() { later(); r.save("plan.docx", v2) })
			w.must(f.Rename(bg, "/plan.docx", "/"+c.aside))
			w.must(f.Rename(bg, "/new.tmp", "/plan.docx"))
			w.must(f.Remove(bg, "/"+c.aside))
			if !*raced {
				t.Fatal("nobody saved in between")
			}
			r.kept("plan.docx", v3, v2)
		})
	}
}

// Somebody saves right after the new file got the name, and before an older
// server is asked what is there: that is not this program's save.
func TestReplace_ASaveRightAfterTheRename(t *testing.T) {
	for name, theirs := range map[string]string{
		"another size": v2, "the same size": pattern("THREE", len(v3)),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			f := r.fs(nil)
			w := runs(t, f, word)
			w.looks("plan.docx")
			w.makes("new.tmp", v3)
			w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
			older(f, true)
			raced := once(f, isRename, true, func() { later(); r.save("plan.docx", theirs) })
			w.must(f.Rename(bg, "/new.tmp", "/plan.docx"))
			w.must(f.Remove(bg, "/old.tmp"))
			if !*raced {
				t.Fatal("nobody saved in between")
			}
			w.saves("plan.docx", v1)
			r.kept("plan.docx", v1, theirs)
		})
	}
}

// Somebody saves right after the document was put back, with a save of the same
// length: what the program had is not that.
func TestReplace_ASaveRightAfterPuttingBack(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	f := r.fs(nil)
	w := runs(t, f, word)
	w.looks("plan.docx")
	w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
	theirs := pattern("ONE", len(v1))
	raced := once(f, isRename, true, func() { later(); r.save("plan.docx", theirs) })
	w.must(f.Rename(bg, "/old.tmp", "/plan.docx"))
	if !*raced {
		t.Fatal("nobody saved in between")
	}
	w.saves("plan.docx", v3)
	r.kept("plan.docx", v3, theirs)
}

// The new file takes longer to upload than a save may take (replaceWindow).
func TestReplace_ASlowUpload(t *testing.T) {
	// The steps around the upload have to fit in it on a machine with a slow
	// disk as well.
	window := 4 * time.Second
	if raceDetector {
		window = 8 * time.Second
	}
	mine, server := replaceWindow, protocolsync.ReplaceWindow
	replaceWindow, protocolsync.ReplaceWindow = window, window
	t.Cleanup(func() { replaceWindow, protocolsync.ReplaceWindow = mine, server })
	for _, c := range []struct {
		name string
		// open: the new file is still open when the document leaves its name.
		// flushed: a flush uploads it and the close finds nothing left to do.
		open, flushed bool
	}{
		{"closed before the document leaves", false, false},
		{"flushed before the document leaves, as WinFsp does", false, true},
		{"closed after it", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			id := r.node("plan.docx").ID
			f := r.fs(nil)
			w := runs(t, f, word)
			w.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			began := make(chan struct{})
			slowly(f, 3*window, func() { close(began) })
			h, err := f.CreateFile(w.ctx, "/new.tmp", os.O_RDWR)
			w.must(err)
			write(t, h, v3, 0)
			closed := make(chan error, 1)
			if c.open {
				w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
				w.must(h.Close(bg))
				<-began
			} else {
				// As on Windows: the program goes on before the close is done.
				go func() {
					var err error
					if c.flushed {
						err = h.Save(bg)
					}
					closed <- errors.Join(err, h.Close(bg))
				}()
				<-began
				w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
				// The document leaves its name only when what takes it is there.
				if n := r.names(); !slices.Contains(n, "new.tmp") {
					t.Errorf("the document left its name before the new file had arrived: %v", n)
				}
			}
			w.must(f.Rename(bg, "/new.tmp", "/plan.docx"))
			w.must(f.Remove(bg, "/old.tmp"))
			if !c.open {
				w.must(<-closed)
			}
			r.kept("plan.docx", v3, v2)
			// The server leaves the upload's time out as well: it is the same
			// document, with its history, and nothing is in the trash.
			if r.node("plan.docx").ID != id {
				t.Error("the document lost its record")
			}
			if in := r.trashed(); len(in) != 0 {
				t.Errorf("in the trash: %q", in)
			}
		})
	}
	t.Run("a new file long after the document left", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		f := r.fs(nil)
		w := runs(t, f, word)
		w.looks("plan.docx")
		later()
		r.save("plan.docx", v2)
		w.must(f.Rename(bg, "/plan.docx", "/kept.docx"))
		time.Sleep(window + window/2)
		w.makes("new.tmp", v3)
		w.must(f.Rename(bg, "/new.tmp", "/plan.docx"))
		if n := r.names(); !slices.Equal(n, []string{"kept.docx", "plan.docx"}) {
			t.Errorf("on the server: %v", n)
		}
	})
}

// The temporary name is there already, left by a save that failed: it is
// emptied and written anew.
func TestReplace_ATemporaryNameThatIsTaken(t *testing.T) {
	for name, c := range map[string]struct {
		left  string
		flags int
		empty bool
	}{
		"opened to be emptied":      {v1, os.O_RDWR | os.O_TRUNC, false},
		"emptied once it is open":   {v1, os.O_RDWR, true}, // as Windows does
		"nothing in it to be taken": {"", os.O_RDWR, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			r.save("new.tmp", c.left)
			w := runs(t, r.fs(nil), word)
			w.looks("plan.docx")
			later()
			r.save("plan.docx", v2)
			h, err := w.f.OpenFile(w.ctx, "/new.tmp", c.flags)
			w.must(err)
			if c.empty {
				w.must(h.Truncate(bg, 0))
			}
			write(t, h, v3, 0)
			w.must(h.Close(bg))
			w.puts("new.tmp", "plan.docx")
			r.kept("plan.docx", v3, v2)
		})
	}
}

// Thousands of files read since do not push out the document somebody works
// on, whether one program read them or one each.
func TestReplace_AfterThousandsOfFiles(t *testing.T) {
	for name, pid := range map[string]func(n int) int{
		"by one program":        func(int) int { return explorer },
		"by a program for each": func(n int) int { return 1000 + n },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.save("plan.docx", v1)
			r.save("held.docx", v1)
			f := r.fs(nil)
			w := runs(t, f, word)
			held, _ := w.reads("held.docx")
			defer func() { _ = held.Close(bg) }()
			w.looks("plan.docx")
			for n := range 3 * ledgerMax {
				l := f.ledger
				if b := l.read(fmt.Sprintf("/many/%d", n), pid(n), &reading{ver: cliclient.FileVersion{Size: int64(n)}}); b != nil {
					l.letGo(b)
				}
				if n == ledgerMax/2 {
					w.looks("plan.docx")
				}
			}
			if n := len(f.ledger.based); n > ledgerMax {
				t.Errorf("%d documents are remembered", n)
			}
			if f.ledger.basisOf("/held.docx", word, time.Now()) == nil {
				t.Error("an open document was forgotten")
			}
			if name == "by one program" && f.ledger.basisOf("/plan.docx", word, time.Now()) == nil {
				t.Error("the document was forgotten")
			}
		})
	}
}

func TestLedger_TheOldestGoesFirst(t *testing.T) {
	l := newLedger()
	for n := range ledgerMax + 1 {
		l.create(fmt.Sprintf("/%d", n), word)
		l.made[fmt.Sprintf("/%d", n)].begun = time.Unix(int64(n), 0)
	}
	if l.made["/0"] != nil || l.made[fmt.Sprintf("/%d", ledgerMax/4)] == nil || l.made[fmt.Sprintf("/%d", ledgerMax)] == nil {
		t.Errorf("%d are left, and not the newest", len(l.made))
	}
}

// An older server does not know the condition on a rename.
func TestReplace_AnOlderServer(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	f := older(r.fs(nil), false)
	w := runs(t, f, word)
	w.looks("plan.docx")
	w.saves("plan.docx", v3)
	w.saves("plan.docx", v1)
	r.kept("plan.docx", v1, "")
	later()
	r.save("plan.docx", v2)
	w.saves("plan.docx", v3)
	r.kept("plan.docx", v3, v2)
}

// The other version cannot be kept: nothing is replaced, the document has its
// name, and the program is told. When it tries again, one copy is made.
func TestReplace_WhatCannotBeKeptIsNotReplaced(t *testing.T) {
	for _, anew := range []bool{false, true} {
		r := newRig(t)
		r.save("plan.docx", v1)
		var heard told
		f := r.fs(heard.to)
		refuse := true
		faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
			if refuse && strings.HasSuffix(req.URL.Path, "/api/files/copy") {
				return &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
			}
			return next.RoundTrip(req)
		}).on(f.cfg.Client)
		w := runs(t, f, word)
		w.looks("plan.docx")
		later()
		r.save("plan.docx", v2)
		if anew {
			w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
			if _, err := f.CreateFile(w.ctx, "/plan.docx", os.O_RDWR); err == nil {
				t.Fatal("the document was replaced")
			}
			r.kept("plan.docx", v2, "")
		} else {
			w.makes("new.tmp", v3)
			w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
			if err := f.Rename(bg, "/new.tmp", "/plan.docx"); err == nil {
				t.Fatal("the document was replaced")
			}
			if n := r.names(); !slices.Equal(n, []string{"new.tmp", "plan.docx"}) {
				t.Errorf("on the server: %v", n)
			}
			same(t, "the document", r.onServer("plan.docx"), v2)
			w.must(f.Remove(bg, "/new.tmp"))
		}
		if n := heard.all(); len(n) != 1 || !strings.Contains(n[0], "It was not saved") {
			t.Errorf("told %q", n)
		}
		same(t, "the document, in the mount", runs(t, f, explorer).looks("plan.docx"), v2)
		refuse = false
		w.saves("plan.docx", v3)
		r.kept("plan.docx", v3, v2)
	}
}

// The other version is kept, and then the new file does not get the name. The
// next try does not keep it twice.
func TestReplace_TryingAgainMakesNoSecondCopy(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	var heard told
	f := r.fs(heard.to)
	refuse := true
	faults(func(req *http.Request, next http.RoundTripper) (*http.Response, error) {
		if req.URL.Query().Get("action") == "rename" && refuse {
			b, _ := io.ReadAll(req.Body)
			if strings.Contains(string(b), path.Base(r.e2e.At("new.tmp"))) {
				return &http.Response{StatusCode: 503, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
			}
			req = req.Clone(req.Context())
			req.Body = io.NopCloser(bytes.NewReader(b))
		}
		return next.RoundTrip(req)
	}).on(f.cfg.Client)
	w := runs(t, f, word)
	w.looks("plan.docx")
	later()
	r.save("plan.docx", v2)
	w.makes("new.tmp", v3)
	w.must(f.Rename(bg, "/plan.docx", "/old.tmp"))
	if err := f.Rename(bg, "/new.tmp", "/plan.docx"); err == nil {
		t.Fatal("the rename went through")
	}
	w.must(f.Rename(bg, "/old.tmp", "/plan.docx")) // as the program does
	w.must(f.Remove(bg, "/new.tmp"))
	refuse = false
	w.saves("plan.docx", v3)
	r.kept("plan.docx", v3, v2)
	if n := heard.all(); len(n) != 1 {
		t.Errorf("told %q", n)
	}
}

// Saving on makes no more copies; a newer save by the other person makes one.
func TestReplace_OneCopyForEachOtherVersion(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	later()
	r.save("plan.docx", v2)
	for n := range 4 {
		w.saves("plan.docx", v3[n:])
	}
	r.kept("plan.docx", v3[3:], v2)
	later()
	r.save("plan.docx", v1)
	for n := range 3 {
		w.saves("plan.docx", v3[n:])
	}
	if n := r.names(); len(n) != 3 {
		t.Errorf("on the server: %v", n)
	}
}

// The copy is a file of its folder: who was let into the document, by a link
// or by name, is not let into it.
func TestReplace_TheCopyIsNoMoreOpen(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	w.saves("plan.docx", v3) // so that it has a record
	doc := r.node("plan.docx")
	if _, err := r.store.CreateShare(bg, &model.Share{NodeID: doc.ID, Token: "to-the-document"}); err != nil {
		t.Fatal(err)
	}
	later()
	r.save("plan.docx", v2)
	w.saves("plan.docx", v1)
	r.kept("plan.docx", v1, v2)
	copied := r.node(beside(t, r, "plan.docx"))
	if copied.ID == doc.ID {
		t.Fatal("the copy has the document's record")
	}
	for id, want := range map[int64]int{doc.ID: 1, copied.ID: 0} {
		if list, err := r.store.ListSharesByNode(bg, id); err != nil || len(list) != want {
			t.Errorf("%d: %d links, want %d (%v)", id, len(list), want, err)
		}
	}
}

// A save that failed half way: the program puts the document back.
func TestReplace_TheDocumentPutBack(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	later()
	r.save("plan.docx", v2)
	w.must(w.f.Rename(bg, "/plan.docx", "/old.tmp"))
	w.must(w.f.Rename(bg, "/old.tmp", "/plan.docx"))
	r.kept("plan.docx", v2, "")
	w.saves("plan.docx", v3)
	r.kept("plan.docx", v3, v2)
}

// A new document gets its name by a rename too, and nothing left the temporary
// name but that document: using it again is no save of it.
func TestReplace_ATemporaryNameUsedAgain(t *testing.T) {
	r := newRig(t)
	w := runs(t, r.fs(nil), word)
	w.makes("new.tmp", v1)
	time.Sleep(2200 * time.Millisecond) // the version settles
	w.must(w.f.Rename(bg, "/new.tmp", "/plan.docx"))
	later()
	r.save("plan.docx", v2)
	w.makes("new.tmp", v3)
	w.must(w.f.Remove(bg, "/new.tmp"))
	r.kept("plan.docx", v2, "")
}

// A file that was there before is moved onto the name: a move, not a save.
func TestReplace_AMoveIsNoSave(t *testing.T) {
	r := newRig(t)
	r.save("plan.docx", v1)
	r.save("other.docx", v3)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	w.looks("other.docx")
	later()
	r.save("plan.docx", v2)
	w.puts("other.docx", "plan.docx")
	r.kept("plan.docx", v3, "")
}

// In an end-to-end encrypted folder the server holds ciphertext, and so does
// the copy: the server copies it, nothing is written anew.
func TestReplace_InAnEncryptedFolder(t *testing.T) {
	e2etest.Skip(t, "it has one of its own")
	r := newRig(t)
	sealed := func(s string) string { return sealedtest.File(s, 40) }
	f := r.fs(nil)
	w := runs(t, f, word)
	w.must(f.Mkdir(bg, "/sealed"))
	r.save("sealed/plan.docx", sealed(v1))
	r.save("sealed/.filex-e2e.json", `{"v":1}`)
	w.looks("sealed/plan.docx")
	later()
	r.save("sealed/plan.docx", sealed(v2))
	w.makes("sealed/new.tmp", sealed(v3))
	w.must(f.Rename(bg, "/sealed/plan.docx", "/sealed/old.tmp"))
	w.must(f.Rename(bg, "/sealed/new.tmp", "/sealed/plan.docx"))
	w.must(f.Remove(bg, "/sealed/old.tmp"))
	same(t, "the document", r.onServer("sealed/plan.docx"), sealed(v3))
	var copies []string
	for _, n := range r.names() {
		if strings.HasPrefix(n, "sealed/plan (conflict ") {
			copies = append(copies, n)
		}
	}
	if len(copies) != 1 {
		t.Fatalf("on the server: %v", r.names())
	}
	same(t, "the copy", r.onServer(copies[0]), sealed(v2))
}

// In a folder that was renamed while the document was open.
func TestReplace_InARenamedFolder(t *testing.T) {
	r := newRig(t)
	f := r.fs(nil)
	w := runs(t, f, word)
	w.must(f.Mkdir(bg, "/a"))
	w.makes("a/plan.docx", v1)
	w.looks("a/plan.docx")
	w.must(f.Rename(bg, "/a", "/b"))
	later()
	r.save("b/plan.docx", v2)
	w.saves("b/plan.docx", v3)
	r.kept("b/plan.docx", v3, v2)
}

// A program that saves with one rename over the document: the server renames
// onto no taken name, so the mount takes the steps.
func TestReplace_OneRenameOverTheDocument(t *testing.T) {
	t.Run("in one step", func(t *testing.T) { oneRenameOver(t, "new.tmp", false) })
	t.Run("deleted first, as macOS does over SMB", func(t *testing.T) { oneRenameOver(t, "new.tmp", true) })
	// FileManager's folder for the next version, on the document's own volume
	t.Run("deleted first, from a folder made for it", func(t *testing.T) {
		oneRenameOver(t, "(A Document Being Saved By TextEdit)/plan.docx", true)
	})
}

func oneRenameOver(t *testing.T, from string, deletes bool) {
	over := func(p *program, content string) {
		p.t.Helper()
		if d := path.Dir(from); d != "." {
			p.must(p.f.Mkdir(bg, "/"+d))
			defer func() { p.must(p.f.Remove(bg, "/"+d)) }()
		}
		p.makes(from, content)
		p.sees("plan.docx")
		p.sees(from)
		if deletes {
			p.must(p.f.Remove(bg, "/plan.docx"))
		}
		p.must(p.f.Rename(bg, "/"+from, "/plan.docx"))
	}
	t.Run("nobody else saved", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		id := r.node("plan.docx").ID
		w := runs(t, r.fs(nil), word)
		w.looks("plan.docx")
		over(w, v2)
		over(w, v3)
		r.kept("plan.docx", v3, "")
		if got := r.node("plan.docx").ID; got != id {
			t.Errorf("the document has another record: %d, was %d", got, id)
		}
	})
	t.Run("somebody else saved", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		w := runs(t, r.fs(nil), word)
		w.looks("plan.docx")
		later()
		r.save("plan.docx", v2)
		over(w, v3)
		r.kept("plan.docx", v3, v2)
	})
	t.Run("a document that is only deleted is in the trash under its name", func(t *testing.T) {
		r := newRig(t)
		r.save("plan.docx", v1)
		id := r.node("plan.docx").ID
		w := runs(t, r.fs(nil), word)
		w.looks("plan.docx")
		w.makes("other.docx", v2)
		w.must(w.f.Remove(bg, "/plan.docx"))
		if n := r.names(); !slices.Equal(n, []string{"other.docx"}) {
			t.Errorf("on the server: %v", n)
		}
		if _, err := r.client().RestoreTrash(bg, id); err != nil {
			t.Fatal(err)
		}
		same(t, "put back from the trash", r.onServer("plan.docx"), v1)
	})
	t.Run("the document out of the way, onto a name made for it", func(t *testing.T) { // ReplaceFile
		r := newRig(t)
		r.save("plan.docx", v1)
		w := runs(t, r.fs(nil), word)
		w.looks("plan.docx")
		later()
		r.save("plan.docx", v2)
		w.makes("new.tmp", v3)
		w.makes("old.tmp", "")
		w.sees("plan.docx")
		w.sees("old.tmp")
		w.puts("new.tmp", "plan.docx")
		r.kept("plan.docx", v3, v2)
	})
}

// What must not be replaced is not.
// rename(2) replaces what is at the name. The mount forgets what it showed
// after AttrTTL, or when it has shown much else since, and `mv` was then told
// "File exists".
func TestReplace_AFileTheMountHasForgottenIsReplaced(t *testing.T) {
	r := newRig(t)
	w := runs(t, r.fs(nil), word)
	r.save("plan.docx", v2)
	w.makes("new.tmp", v1)
	w.sees("plan.docx")
	w.f.Forget("/plan.docx")
	w.f.Forget("/new.tmp")
	if err := w.f.Rename(bg, "/new.tmp", "/plan.docx"); err != nil {
		t.Fatalf("answered %v", err)
	}
	same(t, "the file", r.onServer("plan.docx"), v1)
}

// A folder never takes a file's name, whatever the mount has shown.
func TestReplace_AFolderDoesNotReplaceAFile(t *testing.T) {
	r := newRig(t)
	w := runs(t, r.fs(nil), word)
	if err := w.f.Mkdir(bg, "/plan"); err != nil {
		t.Fatal(err)
	}
	r.save("plan.docx", v1)
	w.f.Forget("/plan")
	if err := w.f.Rename(bg, "/plan", "/plan.docx"); Classify(err) != ErrExists {
		t.Errorf("answered %v", err)
	}
	same(t, "the file", r.onServer("plan.docx"), v1)
}

func TestReplace_ATakenNameIsRefused(t *testing.T) {
	for name, c := range map[string]func(r *rig, w *program) error{
		"nothing may have the name": func(r *rig, w *program) error {
			r.save("plan.docx", v2)
			w.sees("plan.docx")
			return w.f.RenameNew(bg, "/new.tmp", "/plan.docx")
		},
		"the mount has not shown the file": func(r *rig, w *program) error {
			r.save("plan.docx", v2)
			w.f.Forget("/plan.docx")
			return w.f.RenameShown(bg, "/new.tmp", "/plan.docx")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			w := runs(t, r.fs(nil), word)
			w.makes("new.tmp", v1)
			w.sees("new.tmp")
			if err := c(r, w); Classify(err) != ErrExists {
				t.Errorf("answered %v", err)
			}
			same(t, "the other file", r.onServer("plan.docx"), v2)
			same(t, "this one", r.onServer("new.tmp"), v1)
		})
	}
}

// A backup that an editor makes by renaming the document, and deletes: the next
// one of that name does not replace it.
func TestLedger_ABackupIsNotADocumentOfItsOwn(t *testing.T) {
	l := newLedger()
	l.made["/plan.docx"] = &made{by: 7}
	l.based["/plan.docx~"] = map[int][]*basis{7: {{}}}
	if !l.madeBeside("/plan.docx~") {
		t.Fatal("a file that only has such a name")
	}
	l.leaves("/plan.docx", &departed{to: "/plan.docx~", at: time.Now()})
	l.settled("/plan.docx")
	if l.madeBeside("/plan.docx~") {
		t.Fatal("the document's backup")
	}
}
