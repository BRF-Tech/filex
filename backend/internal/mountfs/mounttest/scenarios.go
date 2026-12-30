package mounttest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/brf-tech/filex/backend/internal/mountfs"
)

// Face is a way to attach a drive, under test.
type Face struct {
	// Attach is one more computer with r's docs:// on a drive, until the test
	// ends. change, when given, changes how its file system is made.
	Attach func(t *testing.T, r *Rig, change func(*mountfs.Config)) Disk
	// CloseSays: closing a file tells the program when it was not saved under
	// its name.
	CloseSays bool
	// Differs is what this face cannot do, by scenario, and why.
	Differs map[string]string
}

// Scenario is one thing a drive has to do.
type Scenario struct {
	Name string
	Run  func(t *testing.T, f Face)
}

// Scenarios is all of it.
var Scenarios = []Scenario{
	{"ReadsWhatAnotherComputerSaved", readsWhatAnotherComputerSaved},
	{"AnEditKeepsWhatAnotherComputerSaved", anEditKeepsWhatAnotherComputerSaved},
	{"WhatAProgramAddsIsInTheFile", whatAProgramAddsIsInTheFile},
	{"TwoEditsAtOnceKeepBoth", twoEditsAtOnceKeepBoth},
	{"AnOpenFileNeverMixesTwoVersions", anOpenFileNeverMixesTwoVersions},
	{"AFileWrittenInPiecesIsThatFile", aFileWrittenInPiecesIsThatFile},
	{"ADeletedOpenFileDoesNotComeBack", aDeletedOpenFileDoesNotComeBack},
	{"ARenamedOpenFileIsSavedUnderItsNewName", aRenamedOpenFileIsSavedUnderItsNewName},
	{"ADocumentEditedElsewhereOpensForReading", aDocumentEditedElsewhereOpensForReading},
	{"AReplacingSaveKeepsAnotherComputers", aReplacingSaveKeepsAnotherComputers},
	{"ReplacingSavesInTurnMakeNoCopies", replacingSavesInTurnMakeNoCopies},
	{"ASaveRightAfterAnotherPersonsIsWholeOrRefused", aSaveRightAfterAnotherPersonsIsWholeOrRefused},
	{"ALargeDocumentSavedAgainAndAgain", aLargeDocumentSavedAgainAndAgain},
	{"ManyQuickSaves", manyQuickSaves},
	{"SavesAtTheSameTime", savesAtTheSameTime},
	{"TheSystemsOwnFilesStayHere", theSystemsOwnFilesStayHere},
	{"NamesOfEveryAlphabetStayApart", namesOfEveryAlphabetStayApart},
}

// Run runs the scenarios pick chooses (nil: all) through f.
func Run(t *testing.T, f Face, pick func(name string) bool) {
	names := map[string]bool{}
	for _, s := range Scenarios {
		names[s.Name] = true
		if pick != nil && !pick(s.Name) {
			continue
		}
		t.Run(s.Name, func(t *testing.T) {
			if why, ok := f.Differs[s.Name]; ok {
				t.Skipf("this face differs here: %s", why)
			}
			s.Run(t, f)
		})
	}
	for name := range f.Differs {
		if !names[name] {
			t.Errorf("Differs names %q, which is no scenario", name)
		}
	}
}

func read(t *testing.T, d Disk, name string) string {
	t.Helper()
	b, err := d.Read(name)
	must(t, err)
	return string(b)
}

func whole(t *testing.T, f File) string {
	t.Helper()
	b, err := io.ReadAll(io.NewSectionReader(f, 0, math.MaxInt64))
	must(t, err)
	return string(b)
}

// Issue #195: a file read once came back with its old bytes after another
// computer had changed it, for as long as the mount lived.
func readsWhatAnotherComputerSaved(t *testing.T, f Face) {
	for _, c := range []struct {
		name string
		to   string
	}{
		{"longer", Pattern("new", 9758)},
		{"shorter", Pattern("new", 4000)},
		{"same size", Pattern("new", 9716)},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := NewRig(t, true)
			first := Pattern("old", 9716)
			r.Save("plan.txt", first)
			ttl := 200 * time.Millisecond
			a := f.Attach(t, r, func(c *mountfs.Config) { c.AttrTTL = ttl })
			b := f.Attach(t, r, nil)

			Same(t, "first read", read(t, a, "plan.txt"), first)
			Later()
			must(t, b.Write("plan.txt", []byte(c.to)))
			r.Arrives("plan.txt", c.to)

			time.Sleep(3 * ttl) // past what a listing is trusted for
			Same(t, "after the change", read(t, a, "plan.txt"), c.to)
		})
	}
}

// The other half of #195: an edit made over the old bytes went back to the
// server and took the other computer's change with it.
func anEditKeepsWhatAnotherComputerSaved(t *testing.T, f Face) {
	r := NewRig(t, true)
	r.Save("plan.txt", Pattern("old", 9716))
	ttl := 200 * time.Millisecond
	a := f.Attach(t, r, func(c *mountfs.Config) { c.AttrTTL = ttl })
	_ = read(t, a, "plan.txt")
	Later()
	theirs := Pattern("new", 9758)
	r.Save("plan.txt", theirs)
	time.Sleep(3 * ttl)

	h, err := a.Open("plan.txt", true)
	must(t, err)
	_, err = h.WriteAt([]byte("mine\n"), int64(len(whole(t, h))))
	must(t, err)
	must(t, h.Close())
	r.Arrives("plan.txt", theirs+"mine\n")
	if n := r.Names(); len(n) != 1 {
		t.Errorf("on the server: %v", n)
	}
}

// `echo >>` and a program that saves in place write a part of a file. In an
// encrypted folder what is stored is the whole file encrypted anew.
func whatAProgramAddsIsInTheFile(t *testing.T, f Face) {
	r := NewRig(t, false)
	body := Pattern("x", 5000)
	r.Save("log.txt", body)
	a := f.Attach(t, r, nil)
	for _, part := range []struct {
		at   int
		text string
	}{{len(body), "added at the end\n"}, {2000, "WRITTEN INTO THE MIDDLE"}, {len(body) + 17, "and once more\n"}} {
		h, err := a.Open("log.txt", true)
		must(t, err)
		_, err = h.WriteAt([]byte(part.text), int64(part.at))
		must(t, err)
		must(t, h.Close())
		body = body[:part.at] + part.text + body[min(len(body), part.at+len(part.text)):]
		// In an encrypted folder it is read there with the folder's key: a part
		// that went in as it was would not open.
		r.Arrives("log.txt", body)
	}
	Same(t, "on the drive", read(t, a, "log.txt"), body)
}

// Both computers edit at once: nobody's bytes are lost.
func twoEditsAtOnceKeepBoth(t *testing.T, f Face) {
	r := NewRig(t, true)
	r.Save("plan.txt", Pattern("old", 9716))
	a := f.Attach(t, r, nil)

	h, err := a.Open("plan.txt", true)
	must(t, err)
	_, err = h.WriteAt([]byte("MINE"), 0)
	must(t, err)
	Later()
	theirs := Pattern("new", 9758)
	r.Save("plan.txt", theirs)
	closed := h.Close()

	mine := "MINE" + Pattern("old", 9716)[4:]
	WaitFor(t, "a second file beside the first", func() bool { return len(r.Names()) == 2 })
	Same(t, "the other computer's version", r.OnServer("plan.txt"), theirs)
	for _, n := range r.Names() {
		if n != "plan.txt" {
			if !strings.HasPrefix(n, "plan (conflict ") || !strings.HasSuffix(n, ").txt") {
				t.Errorf("the second copy is called %q", n)
			}
			Same(t, "this computer's version, "+n, r.OnServer(n), mine)
		}
	}
	if f.CloseSays && closed == nil {
		t.Error("close said the file was saved under its name")
	}
}

// A file open here keeps the version it was opened with; a later open gets the
// new one. Neither sees bytes of both.
func anOpenFileNeverMixesTwoVersions(t *testing.T, f Face) {
	r := NewRig(t, true)
	old, now := Pattern("old", 300<<10), Pattern("new", 400<<10)
	r.Save("film.bin", old)
	a := f.Attach(t, r, func(c *mountfs.Config) { c.BlockSize = 64 << 10 })

	h, err := a.Open("film.bin", false)
	must(t, err)
	defer h.Close()
	head := make([]byte, 4096)
	_, err = h.ReadAt(head, 0)
	must(t, err)
	Later()
	r.Save("film.bin", now)
	Same(t, "a later open", read(t, a, "film.bin"), now)

	rest, err := io.ReadAll(io.NewSectionReader(h, int64(len(head)), math.MaxInt64-4096))
	got := string(head) + string(rest)
	if err == nil {
		Same(t, "the file that was open", got, old)
	} else {
		Same(t, "the file that was open, up to its error", got, old[:len(got)])
		t.Logf("the open file ended in: %v", err)
	}
}

// The way Explorer, robocopy and every downloader write: the size first, the
// pieces in whatever order they come.
func aFileWrittenInPiecesIsThatFile(t *testing.T, f Face) {
	r := NewRig(t, true)
	a := f.Attach(t, r, nil)
	body := Pattern("x", 300<<10)
	h, err := a.Create("copy.bin")
	must(t, err)
	must(t, h.Truncate(int64(len(body))))
	const piece = 100 << 10
	for _, at := range []int{piece, 2 * piece, 0} {
		_, err := h.WriteAt([]byte(body[at:at+piece]), int64(at))
		must(t, err)
	}
	must(t, h.Close())
	WaitFor(t, "the file on the server", func() bool { return len(r.Names()) == 1 })
	time.Sleep(200 * time.Millisecond)
	Same(t, "on the server", r.OnServer("copy.bin"), body)
	Same(t, "on the drive", read(t, a, "copy.bin"), body)
	if h := r.History("copy.bin"); len(h) != 0 {
		t.Errorf("a new file has %d older versions", len(h))
	}
}

// A program that writes a file and deletes it before closing it meant to
// delete it.
func aDeletedOpenFileDoesNotComeBack(t *testing.T, f Face) {
	r := NewRig(t, true)
	r.Save("scratch.tmp", "x")
	a := f.Attach(t, r, nil)
	h, err := a.Open("scratch.tmp", true)
	must(t, err)
	_, err = h.WriteAt([]byte("changed"), 0)
	must(t, err)
	must(t, a.Remove("scratch.tmp"))
	must(t, h.Close())
	time.Sleep(500 * time.Millisecond)
	if n := r.Names(); len(n) != 0 {
		t.Errorf("on the server: %v", n)
	}
	if _, err := a.Read("scratch.tmp"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("on the drive: %v", err)
	}
}

// A file renamed while it is open is saved under its new name.
func aRenamedOpenFileIsSavedUnderItsNewName(t *testing.T, f Face) {
	r := NewRig(t, true)
	r.Save("draft.txt", "one\n")
	a := f.Attach(t, r, nil)
	h, err := a.Open("draft.txt", true)
	must(t, err)
	_, err = h.WriteAt([]byte("two\n"), 4)
	must(t, err)
	must(t, a.Rename("draft.txt", "final.txt"))
	_, err = h.WriteAt([]byte("three\n"), 8)
	must(t, err)
	must(t, h.Close())
	r.Arrives("final.txt", "one\ntwo\nthree\n")
	if n := r.Names(); len(n) != 1 {
		t.Errorf("on the server: %v", n)
	}
	Same(t, "on the drive", read(t, a, "final.txt"), "one\ntwo\nthree\n")
}

// The document one computer has open for editing is one the other can read and
// not write, while Word's way of saving goes on as ever.
func aDocumentEditedElsewhereOpensForReading(t *testing.T, f Face) {
	r := NewRig(t, true)
	first, second := Pattern("first", 9000), Pattern("second", 9100)
	r.Save("report.docx", first)
	var heard, others Told
	ada := f.Attach(t, r, func(c *mountfs.Config) { heard.To(c); c.Locks, c.Computer = mountfs.LocksDocuments, "ADA-PC" })
	bora := f.Attach(t, r, func(c *mountfs.Config) { others.To(c); c.Locks, c.Computer = mountfs.LocksDocuments, "BORA-PC" })

	a := &person{t: t, d: ada, how: shapes[1]}
	defer a.closes()
	a.opens(first)
	refused := func(when string) {
		t.Helper()
		h, err := bora.Open("report.docx", true)
		if err == nil {
			_ = h.Close()
		}
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s, opened for writing on the other computer: %v", when, err)
		}
	}
	refused("while it is open")
	Same(t, "read on the other computer", read(t, bora, "report.docx"), first)

	a.saves(second)
	r.Arrives("report.docx", second)
	refused("after a save")
	time.Sleep(1500 * time.Millisecond) // past a look at the open files
	refused("a moment later")
	Same(t, "read after the save", read(t, bora, "report.docx"), second)

	if said := strings.Join(others.All(), "\n"); !strings.Contains(said, "you have it open for editing on ADA-PC") {
		t.Errorf("the other computer said %q", said)
	}
	if said := heard.All(); len(said) != 0 {
		t.Errorf("the first computer said %q", said)
	}
}

// ─────────────── programs that save by replacing the document ─────────────

// Two computers with one document open, saved the way Office saves (GitHub
// #203): what the one who saves second does to the other's save.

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
	// over: the new file is renamed over the document, which gets no other name.
	over bool
}

var shapes = []shape{
	{name: "Excel", fresh: "FB12D600", aside: "70A59A43.tmp"},
	{name: "Word", fresh: "~WRD0001.tmp", aside: "~WRL0002.tmp"},
	{name: "PowerPoint", fresh: "pptA1B2.tmp", aside: "pptC3D4.tmp", lets: true},
	{name: "ReplaceFile", fresh: "report.new", aside: "report.docx~RF1a2b3c.TMP", lets: true},
	{name: "ReplaceFile, with a backup", fresh: "report.new", aside: "report.bak", lets: true, keeps: true},
	{name: "an editor's backup", aside: "report.docx~", lets: true, anew: true},
	{name: "one rename", fresh: ".report.docx.tmp", lets: true, over: true},
}

// person is somebody with the document open in one program.
type person struct {
	t    *testing.T
	d    Disk
	how  shape
	open File
}

const doc = "report.docx"

func (p *person) opens(want string) {
	p.t.Helper()
	p.closes()
	f, err := p.d.Open(doc, true)
	must(p.t, err)
	Same(p.t, "the document as it is opened", whole(p.t, f), want)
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
		must(p.t, err)
	}
	if p.how.keeps {
		if err := p.d.Remove(p.how.aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
			p.t.Fatal(err)
		}
	}
	if !p.how.anew {
		do(p.d.Write(p.how.fresh, []byte(content)))
	}
	p.closes()
	if !p.how.over {
		do(p.d.Rename(doc, p.how.aside))
	}
	if p.how.anew {
		do(p.d.Write(doc, []byte(content)))
	} else {
		do(p.d.Rename(p.how.fresh, doc))
	}
	if !p.how.lets {
		p.opens(content)
	}
	if !p.how.keeps && !p.how.over {
		do(p.d.Remove(p.how.aside))
	}
}

// beside is the one file "report (conflict …).docx".
func beside(t *testing.T, r *Rig) string {
	t.Helper()
	var copies []string
	for _, n := range r.Names() {
		if strings.HasPrefix(n, "report (conflict ") && strings.HasSuffix(n, ").docx") {
			copies = append(copies, n)
		}
	}
	if len(copies) != 1 {
		t.Fatalf("the other computer's save has no file of its own: %v", r.Names())
	}
	return copies[0]
}

func aReplacingSaveKeepsAnotherComputers(t *testing.T, f Face) {
	for _, how := range shapes {
		for _, versions := range []bool{true, false} {
			name := how.name + ", versions kept"
			if !versions {
				name = how.name + ", no versions"
			}
			t.Run(name, func(t *testing.T) {
				r := NewRig(t, versions)
				first, theirs, mine := Pattern("first", 9000), Pattern("theirs", 9100), Pattern("mine", 9200)
				r.Save(doc, first)
				id := r.Node(doc).ID
				var heard, others Told
				a := &person{t: t, d: f.Attach(t, r, heard.To), how: how}
				b := &person{t: t, d: f.Attach(t, r, others.To), how: how}
				defer a.closes()
				defer b.closes()

				a.opens(first)
				b.opens(first)
				Later()
				b.saves(theirs)
				r.Arrives(doc, theirs)
				b.closes()
				Later()
				a.saves(mine)
				r.Arrives(doc, mine)
				time.Sleep(300 * time.Millisecond)

				copied := beside(t, r)
				Same(t, "the other computer's save", r.OnServer(copied), theirs)
				Same(t, "the other computer's save, on the drive", read(t, a.d, copied), theirs)
				if n := heard.All(); len(n) != 1 || !strings.Contains(n[0], copied) {
					t.Errorf("the person who saved second was told %q", n)
				}
				if n := others.All(); len(n) != 0 {
					t.Errorf("the person who saved first was told %q", n)
				}
				// GitHub #197: the document is still the document.
				if versions && !how.keeps && !how.anew {
					if now := r.Node(doc).ID; now != id {
						t.Errorf("the document has a new record: %d, was %d", now, id)
					}
					if h := r.History(doc); !slices.Equal(h, []string{theirs, first}) {
						t.Errorf("the document's history has %d versions", len(h))
					}
				}

				// A backup may go as well, and the copy stays.
				if how.keeps {
					must(t, a.d.Remove(how.aside))
				}

				// The next save has nothing to ask.
				Later()
				a.saves(mine + "more")
				time.Sleep(300 * time.Millisecond)
				Same(t, "the next save", r.OnServer(doc), mine+"more")
				if n := heard.All(); len(n) != 1 {
					t.Errorf("after the next save: %q", n)
				}
				Same(t, "the other computer's save, after it", r.OnServer(copied), theirs)
			})
		}
	}
}

// A known limit, measured. Two people save the same document through a new file
// of the same name, one right after the other. Until word of the first save
// arrives, the second one's drive shows a new file that has just become the
// document. macOS then opens that one instead of making another, and tells the
// program "permission denied" (8 of 120 runs of the saves in turn on macOS 26,
// 51 to 64 ms after the other's rename; filex-windows-lab runs 52437735951 and
// 52445906081; 51 of 3600 saves here, run 52450045028). The document is not
// touched, and the next try succeeds.
func aSaveRightAfterAnotherPersonsIsWholeOrRefused(t *testing.T, f Face) {
	const fresh, aside, rounds = "report.new", "report.bak", 40
	r := NewRig(t, true)
	now := Pattern("first", 9000)
	r.Save(doc, now)
	var heard Told
	people := []Disk{f.Attach(t, r, heard.To), f.Attach(t, r, heard.To)}
	refused := 0
	for n := range rounds {
		d := people[n%2]
		WaitFor(t, "the document as it was saved last", func() bool {
			b, err := d.Read(doc)
			return err == nil && string(b) == now
		})
		next := Pattern(fmt.Sprintf("save %d", n), 9000)
		err := d.Write(fresh, []byte(next))
		if runtime.GOOS == "darwin" && errors.Is(err, fs.ErrPermission) {
			refused++
			Same(t, "the document after a refused save", r.OnServer(doc), now)
			WaitFor(t, "the save to succeed at another try", func() bool { return d.Write(fresh, []byte(next)) == nil })
			err = nil
		}
		must(t, err)
		must(t, d.Rename(doc, aside))
		must(t, d.Rename(fresh, doc))
		must(t, d.Remove(aside))
		now = next
		r.Arrives(doc, now)
	}
	WaitFor(t, "nothing but the document", func() bool { return slices.Equal(r.Names(), []string{doc}) })
	if n := heard.All(); len(n) != 0 {
		t.Errorf("told %q", n)
	}
	t.Logf("KNOWN LIMIT: %d of %d saves right after another person's were refused, and the document stayed whole", refused, rounds)
}

// The other side of it: people who take turns, and one who saves every minute,
// never get a second copy.
func replacingSavesInTurnMakeNoCopies(t *testing.T, f Face) {
	for _, how := range shapes {
		t.Run(how.name, func(t *testing.T) {
			r := NewRig(t, true)
			now := Pattern("first", 9000)
			r.Save(doc, now)
			var heard Told
			a := &person{t: t, d: f.Attach(t, r, heard.To), how: how}
			b := &person{t: t, d: f.Attach(t, r, heard.To), how: how}
			defer a.closes()
			defer b.closes()
			for turn, p := range []*person{a, b, a, b} {
				// The other one's new file, which has just become the document, is
				// shown here until word of that arrives. Who does not wait for it:
				// aSaveRightAfterAnotherPersonsIsWholeOrRefused.
				WaitFor(t, "the other one's new file to be gone", func() bool {
					if how.anew {
						return true
					}
					_, err := p.d.Read(how.fresh)
					return errors.Is(err, fs.ErrNotExist)
				})
				p.opens(now)
				for n := range 5 {
					// The size does not change, and some saves change nothing.
					now = Pattern(string(rune('a'+turn))+string(rune('0'+n/2)), 9000)
					p.saves(now)
				}
				r.Arrives(doc, now)
				p.closes()
			}
			want := []string{doc}
			if how.keeps {
				want = []string{"report.bak", doc}
			}
			WaitFor(t, "nothing but the document", func() bool { return slices.Equal(r.Names(), want) })
			if n := heard.All(); len(n) != 0 {
				t.Errorf("told %q", n)
			}
		})
	}
}

// A document too large to be compared byte by byte (mountfs: 64 MiB): there the
// size and the date have to be enough, and an object store gives it a new date
// at every rename.
func aLargeDocumentSavedAgainAndAgain(t *testing.T, f Face) {
	r := NewRig(t, true)
	const size = 65 << 20
	now := Pattern("first", size)
	r.Save(doc, now)
	var heard Told
	p := &person{t: t, d: f.Attach(t, r, heard.To), how: shapes[1]}
	defer p.closes()
	alone := func(when string) {
		t.Helper()
		WaitFor(t, when, func() bool { return slices.Equal(r.Names(), []string{doc}) })
		Same(t, when, r.OnServer(doc), now)
		if n := heard.All(); len(n) != 0 {
			t.Fatalf("%s: told %q", when, n)
		}
	}
	p.opens(now)
	for n := range 3 {
		now = Pattern(string(rune('a'+n)), size)
		p.saves(now)
		alone("one save after another")
	}

	// Closed, opened again, and saved once more.
	p.closes()
	time.Sleep(1500 * time.Millisecond)
	p.opens(now)
	now = Pattern("reopened", size)
	p.saves(now)
	alone("a save after opening it again")

	// A save that was given up: the document went away and came back.
	p.closes()
	must(t, p.d.Rename(doc, "aside.tmp"))
	must(t, p.d.Rename("aside.tmp", doc))
	now = Pattern("tried again", size)
	p.saves(now)
	alone("a save after one that was given up")

	// And somebody else's is still seen.
	theirs := Pattern("theirs", size+100)
	time.Sleep(1500 * time.Millisecond)
	r.Save(doc, theirs)
	mine := Pattern("mine", size)
	p.saves(mine)
	Same(t, "the document", r.OnServer(doc), mine)
	Same(t, "the other save", r.OnServer(beside(t, r)), theirs)
}

// One person who saves all the time.
func manyQuickSaves(t *testing.T, f Face) {
	r := NewRig(t, true)
	now := Pattern("first", 9000)
	r.Save(doc, now)
	var heard Told
	p := &person{t: t, d: f.Attach(t, r, heard.To), how: shapes[1]}
	defer p.closes()
	p.opens(now)
	for n := range 30 {
		now = Pattern(string(rune('A'+n)), 9000)
		p.saves(now)
	}
	WaitFor(t, "nothing but the document", func() bool { return slices.Equal(r.Names(), []string{doc}) })
	Same(t, "the last save", r.OnServer(doc), now)
	if n := heard.All(); len(n) != 0 {
		t.Errorf("told %q", n)
	}
}

// Two people who save at the very same time, again and again: after every
// round both saves are there.
func savesAtTheSameTime(t *testing.T, f Face) {
	r := NewRig(t, true)
	first := Pattern("first", 9000)
	r.Save(doc, first)
	// save is what a program does, and does again when a step of it fails: for
	// a moment the document has no name while the other one saves. On an object
	// store both can rename the same document away: the one who finds the name
	// taken then has an old copy to delete.
	save := func(d Disk, who, content string) error {
		fresh := who + "-new.tmp"
		if err := d.Write(fresh, []byte(content)); err != nil {
			return err
		}
		var err error
		var old []string
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			aside := fmt.Sprintf("%s-old%d.tmp", who, len(old))
			if err = d.Rename(doc, aside); err != nil {
				continue
			}
			if err = d.Rename(fresh, doc); err != nil {
				if d.Rename(aside, doc) != nil {
					old = append(old, aside)
				}
				continue
			}
			for _, name := range append(old, aside) {
				if err := d.Remove(name); err != nil {
					return err
				}
			}
			return nil
		}
		return err
	}
	on := map[string]Disk{"alice": f.Attach(t, r, nil), "bob": f.Attach(t, r, nil)}
	for who, d := range on {
		Same(t, who, read(t, d, doc), first)
	}
	for n := range 20 {
		type done struct {
			who string
			err error
		}
		ends := make(chan done, 2)
		wrote := map[string]string{}
		for who, d := range on {
			content := Pattern(who+string(rune('A'+n)), 9000)
			wrote[who] = content
			go func() { ends <- done{who, save(d, who, content)} }()
		}
		for range on {
			if d := <-ends; d.err != nil {
				t.Fatalf("round %d, %s: %v", n, d.who, d.err)
			}
		}
		there := map[string]bool{}
		for _, name := range r.Names() {
			if strings.HasSuffix(name, ".tmp") {
				t.Errorf("round %d: %s is left", n, name)
			}
			there[r.OnServer(name)] = true
		}
		for who, content := range wrote {
			if !there[content] {
				t.Fatalf("round %d: what %s saved is gone: %v", n, who, r.Names())
			}
		}
	}
}

// .DS_Store and its like are kept on this computer (mountfs's litter.go): the
// server never has one, and what is saved under such a name and renamed is the
// person's.
func theSystemsOwnFilesStayHere(t *testing.T, f Face) {
	r := NewRig(t, false)
	a := f.Attach(t, r, nil)
	for _, name := range []string{".DS_Store", "._plan.txt", "Thumbs.db", "desktop.ini"} {
		must(t, a.Write(name, []byte("mine")))
		Same(t, name, read(t, a, name), "mine")
	}
	must(t, a.Write("plan.txt", []byte("a plan")))
	must(t, a.Rename("._plan.txt", "letter.txt"))
	must(t, a.Remove("Thumbs.db"))
	r.Arrives("plan.txt", "a plan")
	r.Arrives("letter.txt", "mine")
	if n := r.Names(); len(n) != 2 {
		t.Errorf("on the server: %v", n)
	}
}

// Turkish has İ and i, and I and ı: a drive that does not look at case may take
// none of the four for a letter of the other pair, or a save under one name
// goes over the other file. A name is also kept the way it was spelled, in one
// piece (NFC) or as letters and marks (NFD, what programs on macOS write).
func namesOfEveryAlphabetStayApart(t *testing.T, f Face) {
	r := NewRig(t, false)
	a := f.Attach(t, r, nil)
	apart := norm.NFD.String("Çöğüş ayrışık.txt")

	first := []string{"büyük.bin", "İĞŞ ışık.txt", "Isı.txt", apart}
	for _, name := range first {
		must(t, a.Write(name, []byte("in "+name)))
	}
	for _, name := range []string{"iğş ışık.txt", "ısı.txt"} {
		if b, err := a.Read(name); err == nil {
			t.Fatalf("%q, which is not there, was read: %q", name, b)
		}
		if err := a.Remove(name); err == nil {
			t.Fatalf("%q, which is not there, was deleted", name)
		}
		must(t, a.Write(name, []byte("in "+name)))
	}
	all := append(slices.Clone(first), "iğş ışık.txt", "ısı.txt")
	for _, name := range all {
		Same(t, name, read(t, a, name), "in "+name)
	}
	sameNames(t, r, all)
	for _, name := range r.Names() { // As the server spells them
		want := "in " + name
		if name == norm.NFC.String(apart) {
			want = "in " + apart
		}
		r.Arrives(name, want)
	}
	if d, ok := a.(Folder); ok {
		list, err := os.ReadDir(string(d))
		must(t, err)
		var got []string
		for _, e := range list {
			if n := e.Name(); n != "." && n != ".." { // Windows' WebDAV client lists them too
				got = append(got, n)
			}
		}
		sameSpelling(t, "listed", got, all)
	}

	// A rename onto a name that only looks taken replaces nothing
	must(t, a.Remove("iğş ışık.txt"))
	must(t, a.Rename("ısı.txt", "iğş ışık.txt"))
	must(t, a.Rename(apart, "Işıklı.txt"))
	must(t, a.Write("büyük.bin", []byte("again")))
	Same(t, "İĞŞ", read(t, a, "İĞŞ ışık.txt"), "in İĞŞ ışık.txt")
	Same(t, "iğş", read(t, a, "iğş ışık.txt"), "in ısı.txt")
	r.Arrives("Işıklı.txt", "in "+apart)
	r.Arrives("büyük.bin", "again")
	sameNames(t, r, []string{"büyük.bin", "İĞŞ ışık.txt", "Isı.txt", "iğş ışık.txt", "Işıklı.txt"})
	for _, name := range r.Names() {
		must(t, a.Remove(name))
	}
	sameNames(t, r, nil)
}

func sameNames(t *testing.T, r *Rig, want []string) {
	t.Helper()
	WaitFor(t, "the names on the server", func() bool { return len(r.Names()) == len(want) })
	sameSpelling(t, "on the server", r.Names(), want)
}

// sameSpelling compares two sets of names. ⚠ Not NFD with NFC: an encrypted
// name is always kept in one piece, and the listing of macOS never is.
func sameSpelling(t *testing.T, what string, got, want []string) {
	t.Helper()
	set := func(names []string) []string {
		out := []string{}
		for _, n := range names {
			out = append(out, norm.NFC.String(n))
		}
		slices.Sort(out)
		return out
	}
	if g, w := set(got), set(want); !slices.Equal(g, w) {
		t.Errorf("%s: %q, not %q", what, g, w)
	}
}
