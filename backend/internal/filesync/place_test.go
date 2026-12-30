package filesync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/readableplace"
)

// onDrive makes every folder one of a filex drive from the call'th question on.
func onDrive(t *testing.T, call int) *int {
	t.Helper()
	was, asked := checkPlace, new(int)
	checkPlace = func(p Pair) error {
		if *asked++; *asked < call {
			return nil
		}
		return &readableplace.Error{Path: p.Local, Kind: readableplace.Drive}
	}
	t.Cleanup(func() { checkPlace = was })
	return asked
}

const readable = "the password of the safe is 4711"

func (r *rig) serverHas(text string) bool {
	for _, b := range r.srv.files {
		if strings.Contains(string(b), text) {
			return true
		}
	}
	return false
}

// The instrument: without the question the sentence is on the server.
func TestAnOrdinaryFolderGoesUp(t *testing.T) {
	r := newRig(t)
	r.writeLocal("Plan.docx", readable)
	r.run()
	if !r.serverHas(readable) {
		t.Fatal("the file did not go up")
	}
}

func TestAFolderOnADriveIsNotSynced(t *testing.T) {
	for name, pass := range map[string]func(*Engine) (Result, error){
		"full":   func(e *Engine) (Result, error) { return e.Run(context.Background()) },
		"folder": func(e *Engine) (Result, error) { return e.RunDirs(context.Background(), []string{""}) },
	} {
		// The first question is the start of the pass, the second comes after
		// both sides were read: a drive attached in between.
		for call := 1; call <= 2; call++ {
			t.Run(fmt.Sprint(name, call), func(t *testing.T) {
				r := newRig(t)
				r.writeLocal("old.txt", "old")
				r.writeRemote("theirs.txt", "theirs")
				r.run()
				before, _, err := r.engine.Store.LoadBaseline("p1")
				if err != nil {
					t.Fatal(err)
				}

				r.writeLocal("Plan.docx", readable)
				// Hidden by the drive: it must not be taken for deleted.
				if err := os.Remove(filepath.Join(r.dir, "old.txt")); err != nil {
					t.Fatal(err)
				}
				asked := onDrive(t, call)
				res, err := pass(r.engine)
				var held *readableplace.Error
				if name == "full" || call == 1 {
					if !errors.As(err, &held) {
						t.Fatalf("%s %d: %v", name, call, err)
					}
				} else if len(res.Errors) == 0 {
					t.Fatalf("%s %d: nothing was said", name, call)
				}
				if *asked < call {
					t.Fatalf("%s: asked %d times", name, *asked)
				}
				if r.serverHas(readable) {
					t.Fatalf("%s %d: the sentence is on the server", name, call)
				}
				if _, ok := r.srv.files["old.txt"]; !ok {
					t.Fatalf("%s %d: a file was deleted on the server", name, call)
				}
				if r.readLocal("Plan.docx") != readable || !r.localExists("theirs.txt") {
					t.Fatalf("%s %d: a file here was touched", name, call)
				}
				after, _, err := r.engine.Store.LoadBaseline("p1")
				if err != nil || len(after) != len(before) {
					t.Fatalf("%s %d: the record changed: %d rows, were %d (%v)", name, call, len(after), len(before), err)
				}
			})
		}
	}
}

func TestASingleFileOnADriveIsNotSynced(t *testing.T) {
	r := newRig(t)
	r.writeLocal("Plan.docx", readable)
	r.engine.Pair = Pair{ID: "p1", File: true, Local: filepath.Join(r.dir, "Plan.docx"), Remote: "docs://work/Plan.docx"}
	for call := 1; call <= 2; call++ {
		onDrive(t, call)
		_, err := r.engine.Run(context.Background())
		var held *readableplace.Error
		if !errors.As(err, &held) || r.serverHas(readable) {
			t.Fatalf("%d: %v", call, err)
		}
	}
}

func TestNoPairIsMadeOnADrive(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	from, to := t.TempDir(), t.TempDir()
	p, err := st.AddPair(Pair{Local: from, Remote: "docs://a"})
	if err != nil {
		t.Fatal(err)
	}
	onDrive(t, 1)
	var held *readableplace.Error
	if _, err := st.AddPair(Pair{Local: to, Remote: "docs://b"}); !errors.As(err, &held) {
		t.Fatalf("add: %v", err)
	}
	if _, err := st.MovePairLocal(p.ID, to); !errors.As(err, &held) {
		t.Fatalf("move: %v", err)
	}
	all, err := st.LoadPairs()
	if err != nil || len(all) != 1 || all[0].Local != p.Local {
		t.Fatalf("the pairs changed: %v %v", all, err)
	}
}

// A Samba share of this computer, say: refused until the person says that it
// is not filex's, and again when the pair moves or something else lies there.
func TestAPersonAllowsAPlace(t *testing.T) {
	was := checkPlace
	t.Cleanup(func() { checkPlace = was })
	share, other := t.TempDir(), t.TempDir()
	drive := "samba"
	checkPlace = func(p Pair) error {
		if p.Local != share && p.Local != other {
			return nil
		}
		if drive == "filex" {
			return &readableplace.Error{Path: p.Local, Kind: readableplace.Drive}
		}
		if key := filepath.Base(p.Local) + drive; !slices.Contains(strings.Fields(p.Allowed), key) {
			return &readableplace.Error{Path: p.Local, Kind: readableplace.Served, Key: key}
		}
		return nil
	}
	refused := func(what string, err error) {
		t.Helper()
		var e *readableplace.Error
		if !errors.As(err, &e) {
			t.Fatalf("%s: %v", what, err)
		}
	}

	st := &Store{Dir: t.TempDir()}
	asked := Pair{Local: share, Remote: "docs://a"}
	_, err := st.AddPair(asked)
	refused("add", err)
	said, err := NotFilex(asked)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.AddPair(said)
	if err != nil {
		t.Fatal(err)
	}
	load := func() Pair {
		t.Helper()
		all, err := st.LoadPairs()
		if err != nil || len(all) != 1 {
			t.Fatalf("%v %v", all, err)
		}
		return all[0]
	}
	if err := CheckPlace(load()); err != nil {
		t.Fatalf("the word was not kept: %v", err)
	}

	_, err = st.MovePairLocal(p.ID, other)
	refused("move", err)
	if _, err = st.MovePairNotFilex(p.ID, other); err != nil {
		t.Fatal(err)
	}
	if got := load(); got.Local != other || strings.Contains(got.Allowed, filepath.Base(share)) {
		t.Fatalf("the word for the old folder went along: %+v", got)
	}

	drive = "another"
	refused("another drive there", CheckPlace(load()))
	if _, err := st.AllowPlace(p.ID); err != nil {
		t.Fatal(err)
	}
	if got := load(); CheckPlace(got) != nil || len(strings.Fields(got.Allowed)) != 1 {
		t.Fatalf("%+v", got)
	}
	drive = "filex"
	refused("a drive of filex, allowed before", CheckPlace(load()))
	_, err = st.AllowPlace(p.ID)
	refused("a drive of filex", err)
	_, err = NotFilex(asked)
	refused("a drive of filex, added", err)
}
