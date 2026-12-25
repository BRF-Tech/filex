//go:build linux || windows

package mountfs

// Two computers with one document open, saved the way Office saves (GitHub
// #203): what the one who saves second does to the other's save. Real mounts,
// and nothing but calls every program makes.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// shape is one program's way of putting a new file in a document's place.
type shape struct {
	name string
	// fresh and aside are what it calls the new file and the old one.
	fresh, aside string
	// keeps: the old one stays, as a backup.
	keeps bool
	// lets: the document is closed as soon as it is read, and not held open.
	lets bool
	// anew: the new version is written to the document's own name, once the
	// old one has left it, and not renamed there.
	anew bool
}

var shapes = []shape{
	{name: "Excel", fresh: "FB12D600", aside: "70A59A43.tmp"},
	{name: "Word", fresh: "~WRD0001.tmp", aside: "~WRL0002.tmp"},
	{name: "PowerPoint", fresh: "pptA1B2.tmp", aside: "pptC3D4.tmp", lets: true},
	{name: "ReplaceFile", fresh: "report.new", aside: "report.docx~RF1a2b3c.TMP", lets: true},
	{name: "ReplaceFile, with a backup", fresh: "report.new", aside: "report.bak", lets: true, keeps: true},
	{name: "an editor's backup", aside: "report.docx~", lets: true, anew: true},
}

// person is somebody with the document open in one program.
type person struct {
	t    *testing.T
	at   string
	how  shape
	open *os.File
}

func (p *person) path(name string) string { return filepath.Join(p.at, name) }

func (p *person) opens(want string) {
	p.t.Helper()
	p.closes()
	f, err := openShared(p.path("report.docx"))
	if err != nil {
		p.t.Fatal(err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		p.t.Fatal(err)
	}
	same(p.t, "the document as it is opened", string(b), want)
	p.open = f
	if p.how.lets {
		p.closes()
	}
}

func (p *person) closes() {
	if p.open != nil {
		_ = p.open.Close()
		p.open = nil
	}
}

func (p *person) saves(content string) {
	p.t.Helper()
	do := func(err error) {
		p.t.Helper()
		if err != nil {
			p.t.Fatal(err)
		}
	}
	doc, aside := p.path("report.docx"), p.path(p.how.aside)
	if p.how.keeps {
		if err := os.Remove(aside); err != nil && !os.IsNotExist(err) {
			p.t.Fatal(err)
		}
	}
	if !p.how.anew {
		do(os.WriteFile(p.path(p.how.fresh), []byte(content), 0o644))
	}
	p.closes()
	do(os.Rename(doc, aside))
	if p.how.anew {
		do(os.WriteFile(doc, []byte(content), 0o644))
	} else {
		do(os.Rename(p.path(p.how.fresh), doc))
	}
	if !p.how.lets {
		p.opens(content)
	}
	if !p.how.keeps {
		do(os.Remove(aside))
	}
}

func TestLive_AReplacingSaveKeepsAnotherComputers(t *testing.T) {
	for _, how := range shapes {
		for _, versions := range []bool{true, false} {
			name := how.name + ", versions kept"
			if !versions {
				name = how.name + ", no versions"
			}
			t.Run(name, func(t *testing.T) {
				r := newRigWith(t, versions)
				first, theirs, mine := pattern("first", 9000), pattern("theirs", 9100), pattern("mine", 9200)
				r.save("report.docx", first)
				id := r.node("report.docx").ID
				var heard, others told
				a := &person{t: t, at: r.mounted(heard.to), how: how}
				b := &person{t: t, at: r.mounted(others.to), how: how}
				defer a.closes()
				defer b.closes()

				a.opens(first)
				b.opens(first)
				later()
				b.saves(theirs)
				waitFor(t, "the first save", func() bool {
					got, _ := r.holds("report.docx")
					return got == theirs
				})
				b.closes()
				later()
				a.saves(mine)
				waitFor(t, "the second save", func() bool {
					got, _ := r.holds("report.docx")
					return got == mine
				})
				time.Sleep(300 * time.Millisecond)

				// What is left of the first save, for the record.
				in := func(list []string) bool { return slices.Contains(list, theirs) }
				t.Logf("the replaced save is in the document's history: %v, in the trash: %v; files: %v",
					in(r.history("report.docx")), in(r.trashed()), r.names())

				if how.keeps && len(r.names()) == 2 { // no copy: does it outlive the backup?
					if err := os.Remove(a.path(how.aside)); err != nil {
						t.Fatal(err)
					}
					t.Logf("with the backup deleted, it is in the document's history: %v, in the trash: %v; files: %v",
						in(r.history("report.docx")), in(r.trashed()), r.names())
				}

				var copies []string
				for _, n := range r.names() {
					if strings.HasPrefix(n, "report (conflict ") && strings.HasSuffix(n, ").docx") {
						copies = append(copies, n)
					}
				}
				if len(copies) != 1 {
					t.Fatalf("the other computer's save has no file of its own: %v", r.names())
				}
				same(t, "the other computer's save", r.onServer(copies[0]), theirs)
				same(t, "the other computer's save, in the mount", mustRead(t, a.path(copies[0])), theirs)
				if n := heard.all(); len(n) != 1 || !strings.Contains(n[0], copies[0]) {
					t.Errorf("the person who saved second was told %q", n)
				}
				if n := others.all(); len(n) != 0 {
					t.Errorf("the person who saved first was told %q", n)
				}
				// GitHub #197: the document is still the document.
				if versions && !how.keeps && !how.anew {
					if now := r.node("report.docx").ID; now != id {
						t.Errorf("the document has a new record: %d, was %d", now, id)
					}
					if h := r.history("report.docx"); !slices.Equal(h, []string{theirs, first}) {
						t.Errorf("the document's history has %d versions", len(h))
					}
				}

				// A backup may go as well, and the copy stays.
				if how.keeps {
					if err := os.Remove(a.path(how.aside)); err != nil {
						t.Fatal(err)
					}
				}

				// The next save has nothing to ask.
				later()
				a.saves(mine + "more")
				time.Sleep(300 * time.Millisecond)
				same(t, "the next save", r.onServer("report.docx"), mine+"more")
				if n := heard.all(); len(n) != 1 {
					t.Errorf("after the next save: %q", n)
				}
				same(t, "the other computer's save, after it", r.onServer(copies[0]), theirs)
			})
		}
	}
}

// The other side of it: people who take turns, and one who saves every minute,
// never get a second copy.
func TestLive_ReplacingSavesInTurnMakeNoCopies(t *testing.T) {
	for _, how := range shapes {
		t.Run(how.name, func(t *testing.T) {
			r := newRig(t)
			now := pattern("first", 9000)
			r.save("report.docx", now)
			var heard told
			a := &person{t: t, at: r.mounted(heard.to), how: how}
			b := &person{t: t, at: r.mounted(heard.to), how: how}
			defer a.closes()
			defer b.closes()
			for turn, p := range []*person{a, b, a, b} {
				p.opens(now)
				for n := range 5 {
					// The size does not change, and some saves change nothing.
					now = pattern(string(rune('a'+turn))+string(rune('0'+n/2)), 9000)
					p.saves(now)
				}
				waitFor(t, "the last save", func() bool {
					got, _ := r.holds("report.docx")
					return got == now
				})
				p.closes()
			}
			want := []string{"report.docx"}
			if how.keeps {
				want = []string{"report.bak", "report.docx"}
			}
			waitFor(t, "nothing but the document", func() bool { return slices.Equal(r.names(), want) })
			if n := heard.all(); len(n) != 0 {
				t.Errorf("told %q", n)
			}
		})
	}
}

// A document too large to be compared byte by byte: there the size and the
// date have to be enough, and an object store gives it a new date at every
// rename.
func TestLive_ALargeDocumentSavedAgainAndAgain(t *testing.T) {
	r := newRig(t)
	const size = compareMax + 1<<20
	now := pattern("first", size)
	r.save("report.docx", now)
	var heard told
	p := &person{t: t, at: r.mounted(heard.to), how: shapes[1]}
	defer p.closes()
	alone := func(when string) {
		t.Helper()
		waitFor(t, when, func() bool { return slices.Equal(r.names(), []string{"report.docx"}) })
		same(t, when, r.onServer("report.docx"), now)
		if n := heard.all(); len(n) != 0 {
			t.Fatalf("%s: told %q", when, n)
		}
	}
	p.opens(now)
	for n := range 3 {
		now = pattern(string(rune('a'+n)), size)
		p.saves(now)
		alone("one save after another")
	}

	// Closed, opened again, and saved once more.
	p.closes()
	time.Sleep(1500 * time.Millisecond)
	p.opens(now)
	now = pattern("reopened", size)
	p.saves(now)
	alone("a save after opening it again")

	// A save that was given up: the document went away and came back.
	p.closes()
	for _, step := range [][2]string{{"report.docx", "aside.tmp"}, {"aside.tmp", "report.docx"}} {
		if err := os.Rename(p.path(step[0]), p.path(step[1])); err != nil {
			t.Fatal(err)
		}
	}
	now = pattern("tried again", size)
	p.saves(now)
	alone("a save after one that was given up")

	// And somebody else's is still seen.
	theirs := pattern("theirs", size+100)
	time.Sleep(1500 * time.Millisecond)
	r.save("report.docx", theirs)
	mine := pattern("mine", size)
	p.saves(mine)
	same(t, "the document", r.onServer("report.docx"), mine)
	same(t, "the other save", r.onServer(beside(t, r, "report.docx")), theirs)
}

// One person who saves all the time.
func TestLive_ManyQuickSaves(t *testing.T) {
	r := newRig(t)
	now := pattern("first", 9000)
	r.save("report.docx", now)
	var heard told
	p := &person{t: t, at: r.mounted(heard.to), how: shapes[1]}
	defer p.closes()
	p.opens(now)
	for n := range 30 {
		now = pattern(string(rune('A'+n)), 9000)
		p.saves(now)
	}
	waitFor(t, "nothing but the document", func() bool { return slices.Equal(r.names(), []string{"report.docx"}) })
	same(t, "the last save", r.onServer("report.docx"), now)
	if n := heard.all(); len(n) != 0 {
		t.Errorf("told %q", n)
	}
}

// Two people who save at the very same time, again and again: after every
// round both saves are there.
func TestLive_SavesAtTheSameTime(t *testing.T) {
	r := newRig(t)
	first := pattern("first", 9000)
	r.save("report.docx", first)
	var heard told
	// save is what a program does, and does again when a step of it fails: for
	// a moment the document has no name while the other one saves. On an object
	// store both can rename the same document away: the one who finds the name
	// taken then has an old copy to delete.
	save := func(at, who, content string) error {
		fresh, doc := filepath.Join(at, who+"-new.tmp"), filepath.Join(at, "report.docx")
		if err := os.WriteFile(fresh, []byte(content), 0o644); err != nil {
			return err
		}
		var err error
		var old []string
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			aside := filepath.Join(at, fmt.Sprintf("%s-old%d.tmp", who, len(old)))
			if err = os.Rename(doc, aside); err != nil {
				continue
			}
			if err = os.Rename(fresh, doc); err != nil {
				if os.Rename(aside, doc) != nil {
					old = append(old, aside)
				}
				continue
			}
			for _, name := range append(old, aside) {
				if err := os.Remove(name); err != nil {
					return err
				}
			}
			return nil
		}
		return err
	}
	at := map[string]string{"alice": r.mounted(heard.to), "bob": r.mounted(heard.to)}
	for who := range at {
		same(t, who, mustRead(t, filepath.Join(at[who], "report.docx")), first)
	}
	for n := range 20 {
		type done struct {
			who string
			err error
		}
		ends := make(chan done, 2)
		wrote := map[string]string{}
		for who := range at {
			content := pattern(who+string(rune('A'+n)), 9000)
			wrote[who] = content
			go func() { ends <- done{who, save(at[who], who, content)} }()
		}
		for range at {
			if d := <-ends; d.err != nil {
				t.Fatalf("round %d, %s: %v", n, d.who, d.err)
			}
		}
		there := map[string]bool{}
		for _, name := range r.names() {
			if strings.HasSuffix(name, ".tmp") {
				t.Errorf("round %d: %s is left", n, name)
			}
			there[r.onServer(name)] = true
		}
		for who, content := range wrote {
			if !there[content] {
				t.Fatalf("round %d: what %s saved is gone: %v", n, who, r.names())
			}
		}
	}
	t.Logf("%d files after 20 rounds", len(r.names()))
}
