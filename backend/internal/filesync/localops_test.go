package filesync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// ── harness ───────────────────────────────────────────────────────────────

var errNoServer = errors.New("dial tcp: connection refused")

func (r *rig) do(op LocalOp) LocalOpDone {
	r.t.Helper()
	done, err := r.engine.Store.Do(context.Background(), r.engine.Pair, op, r.engine.GOOS)
	if err != nil {
		r.t.Fatalf("%s %s: %v", op.Op, op.Path, err)
	}
	return done
}

func (r *rig) move(from, to string) { r.t.Helper(); r.do(LocalOp{Op: "move", Path: from, To: to}) }

// remove is what the desktop does: ask, then delete what it is told.
func (r *rig) remove(rel string) {
	r.t.Helper()
	if err := os.RemoveAll(r.do(LocalOp{Op: "remove", Path: rel}).Local); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) refused(op LocalOp, code string) {
	r.t.Helper()
	before := r.tree()
	_, err := r.engine.Store.Do(context.Background(), r.engine.Pair, op, r.engine.GOOS)
	var oe *LocalOpError
	if !errors.As(err, &oe) || oe.Code != code {
		r.t.Errorf("%+v: got %v, want %s", op, err, code)
	}
	if after := r.tree(); !reflect.DeepEqual(before, after) {
		r.t.Errorf("%+v was refused and changed the folder: %v -> %v", op, before, after)
	}
}

// tree is this side: path → content, folders with a slash.
func (r *rig) tree() map[string]string {
	r.t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == r.dir {
			return err
		}
		rel := relOf(r.dir, p)
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		out[rel] = string(b)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *rig) far() map[string]string {
	out := map[string]string{}
	for p, b := range r.srv.files {
		out[p] = string(b)
	}
	for p := range r.srv.dirs {
		if p != "" {
			out[p+"/"] = ""
		}
	}
	return out
}

// same checks that both sides hold exactly want (folders are not named).
func (r *rig) same(want map[string]string) {
	r.t.Helper()
	files := func(m map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range m {
			if !strings.HasSuffix(k, "/") {
				out[k] = v
			}
		}
		return out
	}
	if got := files(r.tree()); !reflect.DeepEqual(got, want) {
		r.t.Errorf("here: %v, want %v", got, want)
	}
	if got := files(r.far()); !reflect.DeepEqual(got, want) {
		r.t.Errorf("server: %v, want %v", got, want)
	}
}

func (r *rig) cut()  { r.srv.listErr = map[string]error{"": errNoServer} }
func (r *rig) back() { r.srv.listErr = nil }

func (r *rig) pending() []string {
	r.t.Helper()
	items, err := r.engine.Store.Pending(context.Background(), r.engine.Pair, r.engine.GOOS)
	if err != nil {
		r.t.Fatal(err)
	}
	out := []string{}
	for _, it := range items {
		s := it.Kind + " " + it.Path
		if it.From != "" {
			s += " <- " + it.From
		}
		if it.Problem != nil {
			s += " !" + *it.Problem
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

func (r *rig) wantPending(want ...string) {
	r.t.Helper()
	got := r.pending()
	sort.Strings(got)
	sort.Strings(want)
	if len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		r.t.Errorf("pending: %q, want %q", got, want)
	}
}

// settled: another pass has nothing to do, and nothing waits.
func (r *rig) settled() {
	r.t.Helper()
	if res := r.run(); res.Planned != 0 || res.Waiting != 0 || len(res.Errors) > 0 {
		r.t.Errorf("not settled: planned %d, waiting %d, errors %v", res.Planned, res.Waiting, res.Errors)
	}
}

// synced starts a pair that is in step with files on both sides.
func synced(t *testing.T, files ...string) *rig {
	t.Helper()
	r := newRig(t)
	for _, f := range files {
		r.writeRemote(f, "body of "+f)
	}
	r.run()
	r.srv.uploads, r.srv.downloads = 0, 0
	return r
}

// ── the moves ─────────────────────────────────────────────────────────────

// ⭐ The reason for all of it: a rename without a server is a rename on the
// server afterwards, not a deletion and an upload.
func TestOfflineMoveIsAMoveOnTheServer(t *testing.T) {
	for _, restamp := range []bool{false, true} {
		for _, targeted := range []bool{false, true} {
			t.Run(fmt.Sprintf("restamp=%t targeted=%t", restamp, targeted), func(t *testing.T) {
				r := synced(t, "a.txt", "Dir/one.txt", "Dir/In/two.txt")
				r.srv.restamp = restamp
				file, dir, deep := r.srv.id("a.txt"), r.srv.id("Dir"), r.srv.id("Dir/In/two.txt")
				r.cut()
				r.do(LocalOp{Op: "mkdir", Path: "New"})
				r.move("a.txt", "New/b.txt")
				r.move("Dir", "New/Moved")
				r.wantPending("move New/b.txt <- a.txt", "move New/Moved <- Dir")
				if _, err := r.engine.Run(context.Background()); !errors.Is(err, errNoServer) {
					t.Fatalf("a pass without a server: %v", err)
				}
				r.wantPending("move New/b.txt <- a.txt", "move New/Moved <- Dir")
				r.back()
				if targeted {
					if _, err := r.engine.RunDirs(context.Background(), []string{"New"}); err != nil {
						t.Fatal(err)
					}
				} else {
					r.run()
				}
				r.same(map[string]string{"New/b.txt": "body of a.txt", "New/Moved/one.txt": "body of Dir/one.txt", "New/Moved/In/two.txt": "body of Dir/In/two.txt"})
				if r.srv.id("New/b.txt") != file || r.srv.id("New/Moved") != dir || r.srv.id("New/Moved/In/two.txt") != deep {
					t.Error("the server has new items instead of the moved ones")
				}
				if r.srv.uploads != 0 || r.srv.downloads != 0 {
					t.Errorf("%d upload(s), %d download(s) for a move", r.srv.uploads, r.srv.downloads)
				}
				r.wantPending()
				r.settled()
			})
		}
	}
}

func TestOfflineMovesInARow(t *testing.T) {
	r := synced(t, "a.txt", "b.txt", "Dir/x.txt")
	ida, idb, idx := r.srv.id("a.txt"), r.srv.id("b.txt"), r.srv.id("Dir/x.txt")
	r.cut()
	// Two renames of one file are one.
	r.move("Dir/x.txt", "Dir/y.txt")
	r.move("Dir/y.txt", "z.txt")
	r.wantPending("move z.txt <- Dir/x.txt")
	// There and back is none.
	r.move("Dir", "Else")
	r.move("Else", "Dir")
	r.wantPending("move z.txt <- Dir/x.txt")
	// Two names swapped.
	r.move("a.txt", "t.txt")
	r.move("b.txt", "a.txt")
	r.move("t.txt", "b.txt")
	r.back()
	r.run()
	r.same(map[string]string{"a.txt": "body of b.txt", "b.txt": "body of a.txt", "z.txt": "body of Dir/x.txt"})
	if r.srv.id("a.txt") != idb || r.srv.id("b.txt") != ida || r.srv.id("z.txt") != idx {
		t.Error("the items did not follow their names")
	}
	if r.srv.uploads+r.srv.downloads != 0 {
		t.Errorf("%d upload(s), %d download(s)", r.srv.uploads, r.srv.downloads)
	}
	r.settled()
}

// A folder renamed, a file edited in it, one taken out of it, one put in.
func TestOfflineMoveWithEditsInside(t *testing.T) {
	r := synced(t, "Dir/a.txt", "Dir/b.txt", "Dir/c.txt", "out.txt")
	ids := map[string]int64{"New/a.txt": r.srv.id("Dir/a.txt"), "b.txt": r.srv.id("Dir/b.txt"), "New/out.txt": r.srv.id("out.txt")}
	r.cut()
	r.move("Dir", "New")
	r.writeLocal("New/a.txt", "edited")
	r.move("New/b.txt", "b.txt")
	r.move("out.txt", "New/out.txt")
	r.remove("New/c.txt")
	src := filepath.Join(t.TempDir(), "added.txt")
	if err := os.WriteFile(src, []byte("added"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.do(LocalOp{Op: "add", Path: "New/added.txt", Local: src})
	r.wantPending("move New <- Dir", "move b.txt <- New/b.txt", "move New/out.txt <- out.txt",
		"changed New/a.txt", "remove New/c.txt", "new New/added.txt")
	r.back()
	r.run()
	r.same(map[string]string{"New/a.txt": "edited", "b.txt": "body of Dir/b.txt", "New/out.txt": "body of out.txt", "New/added.txt": "added"})
	for rel, id := range ids {
		if r.srv.id(rel) != id {
			t.Errorf("%s is a new item on the server", rel)
		}
	}
	if r.srv.uploads != 2 {
		t.Errorf("%d uploads, want the edited and the added file", r.srv.uploads)
	}
	r.wantPending()
	r.settled()
}

// The name was freed by deleting what had it.
func TestOfflineMoveOverADeletedItem(t *testing.T) {
	t.Run("as it was", func(t *testing.T) {
		r := synced(t, "a.txt", "b.txt", "D/x.txt", "E/x.txt")
		r.srv.takesTrees = true
		id := r.srv.id("a.txt")
		r.cut()
		r.remove("b.txt")
		r.move("a.txt", "b.txt")
		r.remove("E")
		r.move("D", "E")
		r.back()
		r.run()
		r.same(map[string]string{"b.txt": "body of a.txt", "E/x.txt": "body of D/x.txt"})
		if r.srv.id("b.txt") != id {
			t.Error("b.txt is not the moved item")
		}
		r.wantPending()
		r.settled()
	})
	t.Run("changed there since", func(t *testing.T) {
		r := synced(t, "a.txt", "b.txt")
		r.cut()
		r.remove("b.txt")
		r.move("a.txt", "b.txt")
		r.back()
		r.writeRemote("b.txt", "somebody's work")
		r.run()
		r.same(map[string]string{"b.txt": "somebody's work", "b (2).txt": "body of a.txt"})
		r.wantPending("b (2).txt <- a.txt !name_taken_there")
		r.settled()
	})
}

// ── the server moved on ───────────────────────────────────────────────────

func TestOfflineMoveMeetsAChangedServer(t *testing.T) {
	cases := []struct {
		name    string
		here    func(r *rig)
		there   func(r *rig)
		want    map[string]string
		moved   string // the item that has to be a.txt's
		pending []string
	}{
		{"content there", nil,
			func(r *rig) { r.writeRemote("a.txt", "theirs") },
			map[string]string{"b.txt": "theirs"}, "b.txt", nil},
		{"content on both sides", func(r *rig) { r.writeLocal("b.txt", "mine") },
			func(r *rig) { r.writeRemote("a.txt", "theirs") },
			nil, "b.txt", nil},
		{"the name is taken there", nil,
			func(r *rig) { r.writeRemote("b.txt", "another") },
			map[string]string{"b.txt": "another", "b (2).txt": "body of a.txt"}, "b (2).txt",
			[]string{"b (2).txt <- a.txt !name_taken_there"}},
		{"moved elsewhere there", nil,
			func(r *rig) { _ = r.srv.Move(context.Background(), "docs://work/a.txt", "docs://work/theirs.txt") },
			map[string]string{"theirs.txt": "body of a.txt"}, "theirs.txt",
			[]string{"b.txt <- a.txt !gone_there"}},
		{"deleted there", nil,
			func(r *rig) { _ = r.srv.Remove(context.Background(), "docs://work/a.txt") },
			map[string]string{}, "",
			[]string{"b.txt <- a.txt !gone_there"}},
		{"deleted there, edited here", func(r *rig) { r.writeLocal("b.txt", "mine") },
			func(r *rig) { _ = r.srv.Remove(context.Background(), "docs://work/a.txt") },
			map[string]string{"b.txt": "mine"}, "",
			[]string{"b.txt <- a.txt !gone_there", "b.txt !kept_edit"}},
		{"refused", nil,
			func(r *rig) {
				r.srv.moveErr = func(string, string) error { return fmt.Errorf("%w: HTTP 403", ErrRefused) }
			},
			map[string]string{"a.txt": "body of a.txt"}, "a.txt",
			[]string{"a.txt !refused_there"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := synced(t, "a.txt")
			id := r.srv.id("a.txt")
			r.cut()
			r.move("a.txt", "b.txt")
			if c.here != nil {
				c.here(r)
			}
			r.engine.Run(context.Background()) //nolint:errcheck // it notes that nobody is there
			c.there(r)
			r.back()
			r.run()
			if c.want != nil {
				r.same(c.want)
			} else {
				// Both versions, on both sides, and this side's keeps the name.
				here := r.tree()
				if len(here) != 2 || here["b.txt"] != "mine" || !reflect.DeepEqual(here, r.far()) {
					t.Errorf("here %v, server %v", here, r.far())
				}
				found := false
				for _, p := range r.pending() {
					found = found || p == "b.txt !both_kept"
				}
				if !found {
					t.Errorf("the second copy is not told of: %q", r.pending())
				}
			}
			if c.moved != "" && r.srv.id(c.moved) != id {
				t.Errorf("%s is not the item that was a.txt", c.moved)
			}
			if c.want != nil {
				r.wantPending(c.pending...)
			}
			r.settled()
			r.do(LocalOp{Op: "dismiss"})
			r.wantPending()
		})
	}
}

func TestOfflineDeleteMeetsAChangedServer(t *testing.T) {
	r := synced(t, "a.txt", "b.txt")
	r.cut()
	r.remove("a.txt")
	r.remove("b.txt")
	r.engine.Run(context.Background()) //nolint:errcheck
	r.writeRemote("a.txt", "theirs")
	r.back()
	r.run()
	r.same(map[string]string{"a.txt": "theirs"})
	r.wantPending("a.txt !came_back")
	r.settled()
}

// A deletion the server does not allow: what may not go comes back, with the
// folder it is in, and is said once.
func TestOfflineDeleteRefused(t *testing.T) {
	r := synced(t, "Dir/keep.txt", "Dir/go.txt", "b.txt")
	r.cut()
	r.remove("Dir")
	r.engine.Run(context.Background()) //nolint:errcheck
	r.back()
	r.srv.removeErr = func(rel string) error {
		if at("Dir/keep.txt", rel) {
			return fmt.Errorf("%w: HTTP 403", ErrRefused)
		}
		return nil
	}
	r.run()
	r.run()
	r.same(map[string]string{"b.txt": "body of b.txt", "Dir/keep.txt": "body of Dir/keep.txt"})
	r.wantPending("Dir/keep.txt !delete_refused")
	r.settled()
}

// The folder it was moved into was deleted there meanwhile.
func TestOfflineMoveIntoAFolderDeletedThere(t *testing.T) {
	r := synced(t, "a.txt", "Dir/x.txt")
	id := r.srv.id("a.txt")
	r.cut()
	r.move("a.txt", "Dir/a.txt")
	r.back()
	for _, p := range []string{"Dir/x.txt", "Dir"} {
		if err := r.srv.Remove(context.Background(), "docs://work/"+p); err != nil {
			t.Fatal(err)
		}
	}
	r.run()
	r.same(map[string]string{"Dir/a.txt": "body of a.txt"})
	if r.srv.id("Dir/a.txt") != id {
		t.Error("not the same item")
	}
	r.wantPending("Dir/a.txt <- a.txt !folder_made_again")
	r.settled()
}

// A refused move into another folder comes back even when the old folder was
// deleted here afterwards - and is not deleted on the server with it.
func TestRefusedMoveOutOfADeletedFolder(t *testing.T) {
	r := synced(t, "Old/a.txt", "Old/b.txt", "Shut/x.txt")
	r.cut()
	r.move("Old/a.txt", "Shut/a.txt")
	r.remove("Old")
	r.back()
	r.srv.moveErr = func(_, to string) error {
		if strings.HasPrefix(to, "Shut/") {
			return ErrRefused
		}
		return nil
	}
	r.run()
	r.same(map[string]string{"Old/a.txt": "body of Old/a.txt", "Shut/x.txt": "body of Shut/x.txt"})
	r.wantPending("Old/a.txt !refused_there")
	r.settled()
}

// A locked file waits alone: nothing is deleted, uploaded or fetched for it,
// and everything else goes on.
func TestABlockedMoveWaitsAlone(t *testing.T) {
	r := synced(t, "D/a.txt", "D/c.txt", "E/x.txt", "f.txt")
	id := r.srv.id("D/a.txt")
	r.cut()
	r.move("D/a.txt", "E/a.txt")
	r.move("f.txt", "g.txt")
	r.remove("D")
	r.writeLocal("D/a.txt", "a new file with the old name")
	r.back()
	r.srv.moveErr = func(from, _ string) error {
		if from == "D/a.txt" {
			return ErrBlocked
		}
		return nil
	}
	for i := 0; i < 2; i++ {
		res := r.run()
		if res.Waiting != 1 {
			t.Fatalf("waiting %d", res.Waiting)
		}
		if string(r.srv.files["D/a.txt"]) != "body of D/a.txt" || r.srv.files["g.txt"] == nil || r.srv.files["D/c.txt"] != nil {
			t.Fatalf("server: %v", r.far())
		}
		if r.readLocal("E/a.txt") != "body of D/a.txt" {
			t.Fatal("the moved file here was touched")
		}
	}
	found := false
	for _, p := range r.pending() {
		found = found || p == "move E/a.txt <- D/a.txt !busy_there"
	}
	if !found {
		t.Errorf("pending: %q", r.pending())
	}
	r.srv.moveErr = nil
	r.run()
	r.same(map[string]string{"E/a.txt": "body of D/a.txt", "E/x.txt": "body of E/x.txt", "g.txt": "body of f.txt", "D/a.txt": "a new file with the old name"})
	if r.srv.id("E/a.txt") != id {
		t.Error("not the same item")
	}
	r.settled()
}

// The name taken there, and the item moved on here meanwhile.
func TestTakenNameWithLaterMoves(t *testing.T) {
	r := synced(t, "a.txt", "D/x.txt", "k.txt")
	id, idk := r.srv.id("a.txt"), r.srv.id("k.txt")
	r.cut()
	r.move("a.txt", "D/b.txt")
	r.move("k.txt", "D/k2.txt")
	r.move("D", "E")
	r.writeRemote("D/b.txt", "theirs")
	r.back()
	r.run()
	r.same(map[string]string{"E/b.txt": "theirs", "E/b (2).txt": "body of a.txt", "E/x.txt": "body of D/x.txt", "E/k2.txt": "body of k.txt"})
	if r.srv.id("E/b (2).txt") != id || r.srv.id("E/k2.txt") != idk {
		t.Error("not the same items")
	}
	r.settled()
}

// ── stopped in the middle ─────────────────────────────────────────────────

type killed struct{}

// killAt runs f and stops it dead at the n-th time it comes to step.
func killAt(t *testing.T, step string, n int, f func()) {
	t.Helper()
	seen := 0
	opStep = func(s string) {
		if s == step {
			if seen++; seen == n {
				panic(killed{})
			}
		}
	}
	defer func() {
		opStep = func(string) {}
		if r := recover(); r != nil {
			if _, ok := r.(killed); !ok {
				panic(r)
			}
			return
		}
		t.Fatalf("never came to %q for the %d. time", step, n)
	}()
	f()
}

// ⭐ Whatever the moment the program is killed at: nothing is lost, nothing is
// done twice, and the item on the server stays the same one.
func TestKilledInTheMiddleOfAMove(t *testing.T) {
	type point struct {
		step string
		n    int
		made bool // the move had been made here
	}
	doing := []point{{"before intent", 1, false}, {"before disk", 1, false}, {"after disk", 1, true}, {"before done", 1, true}}
	sending := []point{{"before send", 1, true}, {"after send", 1, true}, {"before forget", 1, true},
		{"before send", 2, true}, {"after send", 2, true}, {"before forget", 2, true}}
	check := func(t *testing.T, r *rig, ids map[string]int64, made bool) {
		t.Helper()
		// A new program: nothing in memory.
		r.engine = &Engine{Pair: r.engine.Pair, API: r.srv, Store: r.engine.Store, Now: r.engine.Now}
		r.back()
		r.run()
		want := map[string]string{"D/a.txt": "body of a.txt", "D/x.txt": "edited", "z.txt": "body of y.txt"}
		if !made {
			want = map[string]string{"a.txt": "body of a.txt", "D/x.txt": "edited", "z.txt": "body of y.txt"}
		}
		r.same(want)
		for rel, id := range ids {
			if !made && rel == "D/a.txt" {
				rel = "a.txt"
			}
			if r.srv.id(rel) != id {
				t.Errorf("%s is another item on the server now", rel)
			}
		}
		if len(r.srv.moves) != len(uniq(r.srv.moves)) {
			t.Errorf("moved twice: %q", r.srv.moves)
		}
		if r.srv.uploads != 1 {
			t.Errorf("%d uploads, want the edited file's only", r.srv.uploads)
		}
		r.wantPending()
		r.settled()
	}
	start := func(t *testing.T) (*rig, map[string]int64) {
		r := synced(t, "a.txt", "D/x.txt", "y.txt")
		ids := map[string]int64{"D/a.txt": r.srv.id("a.txt"), "z.txt": r.srv.id("y.txt")}
		r.cut()
		r.move("y.txt", "z.txt")
		r.writeLocal("D/x.txt", "edited")
		return r, ids
	}
	for _, p := range doing {
		t.Run(p.step, func(t *testing.T) {
			r, ids := start(t)
			killAt(t, p.step, p.n, func() { r.move("a.txt", "D/a.txt") })
			check(t, r, ids, p.made)
		})
	}
	for _, p := range sending {
		t.Run(fmt.Sprintf("%s %d", p.step, p.n), func(t *testing.T) {
			r, ids := start(t)
			r.move("a.txt", "D/a.txt")
			r.back()
			killAt(t, p.step, p.n, func() { r.run() })
			check(t, r, ids, true)
		})
	}
	t.Run("the answer is lost", func(t *testing.T) {
		r, ids := start(t)
		r.move("a.txt", "D/a.txt")
		r.back()
		r.srv.moveCut = errNoServer
		if _, err := r.engine.Run(context.Background()); !errors.Is(err, errNoServer) {
			t.Fatalf("the pass went on: %v", err)
		}
		r.srv.moveCut = nil
		check(t, r, ids, true)
	})
	t.Run("a power cut in the middle of the list", func(t *testing.T) {
		r, _ := start(t)
		file := r.engine.Store.opsPath("p1")
		if err := os.WriteFile(file, []byte(`{"intents":[{"fr`), 0o600); err != nil {
			t.Fatal(err)
		}
		r.back()
		r.run()
		// Not a move any more, but no file is lost by it.
		r.same(map[string]string{"a.txt": "body of a.txt", "D/x.txt": "edited", "z.txt": "body of y.txt"})
		if _, err := os.Stat(file + ".unreadable"); err != nil {
			t.Error(err)
		}
	})
}

func uniq(in []string) map[string]bool {
	out := map[string]bool{}
	for _, s := range in {
		out[s] = true
	}
	return out
}

// Killed while the server's other name was being given here.
func TestKilledWhileTakingAnotherName(t *testing.T) {
	for _, step := range []string{"before send", "after send", "before forget"} {
		t.Run(step, func(t *testing.T) {
			r := synced(t, "a.txt")
			id := r.srv.id("a.txt")
			r.cut()
			r.move("a.txt", "b.txt")
			r.writeRemote("b.txt", "theirs")
			r.back()
			killAt(t, step, 1, func() { r.run() })
			r.run()
			r.same(map[string]string{"b.txt": "theirs", "b (2).txt": "body of a.txt"})
			if r.srv.id("b (2).txt") != id || len(r.srv.moves) != 1 {
				t.Errorf("moves %q", r.srv.moves)
			}
			r.settled()
		})
	}
}

// ── while a pass works ────────────────────────────────────────────────────

// ⭐ A rename in the window while the pass waits for the server's listing: the
// old name missing in one picture and the new one in neither must not read as
// a deletion.
func TestMoveWhileThePassLists(t *testing.T) {
	for _, targeted := range []bool{false, true} {
		t.Run(fmt.Sprintf("targeted=%t", targeted), func(t *testing.T) {
			r := synced(t, "D/a.txt", "x.txt")
			id := r.srv.id("D/a.txt")
			r.engine.API = &midway{fakeServer: r.srv, at: 2, f: func() { r.move("D/a.txt", "b.txt") }}
			r.engine.notes = nil
			var err error
			if targeted {
				_, err = r.engine.RunDirs(context.Background(), []string{"", "D"})
			} else {
				_, err = r.engine.Run(context.Background())
			}
			if err != nil {
				t.Fatal(err)
			}
			if r.srv.files["D/a.txt"] == nil && r.srv.files["b.txt"] == nil {
				t.Fatal("deleted on the server")
			}
			r.run()
			r.same(map[string]string{"b.txt": "body of D/a.txt", "x.txt": "body of x.txt"})
			if r.srv.id("b.txt") != id || r.srv.uploads != 0 {
				t.Errorf("not the same item (%d uploads)", r.srv.uploads)
			}
			r.settled()
		})
	}
}

// midway runs f inside the at-th listing.
type midway struct {
	*fakeServer
	n, at int
	f     func()
}

func (m *midway) List(ctx context.Context, remote string) (*Listing, error) {
	l, err := m.fakeServer.List(ctx, remote)
	if m.n++; m.n == m.at {
		m.f()
	}
	return l, err
}

func TestDoWhileThePairIsWorkedOn(t *testing.T) {
	r := synced(t, "a.txt")
	old := workWait
	workWait = 50 * time.Millisecond
	defer func() { workWait = old }()
	release, err := r.engine.Store.lockWork(context.Background(), "p1", 0)
	if err != nil {
		t.Fatal(err)
	}
	r.refused(LocalOp{Op: "move", Path: "a.txt", To: "b.txt"}, OpSyncRunning)
	release()
	// The watcher holds the pair for as long as it runs: that is no hindrance.
	lk, err := r.engine.Store.LockPair("p1")
	if err != nil {
		t.Fatal(err)
	}
	r.move("a.txt", "b.txt")
	// One of a filex that knows nothing of the work lock is.
	if err := os.WriteFile(r.engine.Store.lockPath("p1"), []byte(`{"pid":1}`), 0o600); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("Windows does not let a held lock file be written")
		}
		t.Fatal(err)
	}
	r.refused(LocalOp{Op: "move", Path: "b.txt", To: "c.txt"}, OpSyncRunning)
	lk.Release()
}

// ── what is refused ───────────────────────────────────────────────────────

func TestLocalOpsRefused(t *testing.T) {
	r := newRig(t)
	for _, f := range []string{"a.txt", "b.txt", "Dir/x.txt", "Dir/In/y.txt", "Read/r.txt", "Read/Mine/m.txt", "Sealed/.filex-e2e.json", "Sealed/s.txt", "Holds/Sealed/.filex-e2e.json", "Holds/h.txt"} {
		r.writeRemote(f, "body of "+f)
	}
	r.srv.readOnly = map[string]bool{"Read": true}
	r.run()
	r.cut()
	src := filepath.Join(t.TempDir(), "n.txt")
	if err := os.WriteFile(src, []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		op   LocalOp
		code string
	}{
		{LocalOp{Op: "move", Path: "a.txt", To: "b.txt"}, OpNameTaken},
		{LocalOp{Op: "add", Path: "a.txt", Local: src}, OpNameTaken},
		{LocalOp{Op: "mkdir", Path: "Dir"}, OpNameTaken},
		{LocalOp{Op: "move", Path: "a.txt", To: "sub/../c.txt"}, OpOutsidePair},
		{LocalOp{Op: "move", Path: "../a.txt", To: "c.txt"}, OpOutsidePair},
		{LocalOp{Op: "remove", Path: ""}, OpOutsidePair},
		{LocalOp{Op: "move", Path: "Dir", To: "Dir/In/Dir"}, OpNameInvalid},
		{LocalOp{Op: "move", Path: "a.txt", To: ".filex-e2e.json"}, OpNameInvalid},
		{LocalOp{Op: "mkdir", Path: ".versions"}, OpNameInvalid},
		{LocalOp{Op: "mkdir", Path: strings.Repeat("n", 300)}, OpNameInvalid},
		{LocalOp{Op: "move", Path: "gone.txt", To: "c.txt"}, OpNotHere},
		{LocalOp{Op: "move", Path: "a.txt", To: "Gone/a.txt"}, OpNotHere},
		{LocalOp{Op: "add", Path: "c.txt", Local: filepath.Join(r.dir, "nothing")}, OpFailed},
		{LocalOp{Op: "add", Path: "Sealed/c.txt", Local: src}, OpEncrypted},
		{LocalOp{Op: "move", Path: "a.txt", To: "Sealed/a.txt"}, OpEncrypted},
		{LocalOp{Op: "move", Path: "Sealed/s.txt", To: "s.txt"}, OpEncrypted},
		{LocalOp{Op: "remove", Path: "Sealed/s.txt"}, OpEncrypted},
		{LocalOp{Op: "remove", Path: "Sealed"}, OpEncrypted},
		{LocalOp{Op: "move", Path: "Holds", To: "Held"}, OpEncrypted},
		{LocalOp{Op: "remove", Path: "Read/r.txt"}, OpReadOnly},
		{LocalOp{Op: "add", Path: "Read/n.txt", Local: src}, OpReadOnly},
		{LocalOp{Op: "move", Path: "a.txt", To: "Read/a.txt"}, OpReadOnly},
	} {
		r.refused(c.op, c.code)
	}
	// A folder below a read-only one that may be written into.
	r.move("Read/Mine/m.txt", "Read/Mine/n.txt")
	// The key deleted here does not make it an ordinary folder.
	if err := os.Remove(filepath.Join(r.dir, "Sealed", ".filex-e2e.json")); err != nil {
		t.Fatal(err)
	}
	r.refused(LocalOp{Op: "move", Path: "Sealed/s.txt", To: "s.txt"}, OpEncrypted)
	// Nothing half-copied is left behind.
	for name := range r.tree() {
		if strings.Contains(name, ".filex-part-") {
			t.Errorf("left behind: %s", name)
		}
	}
	// A free name instead of a taken one.
	if done := r.do(LocalOp{Op: "add", Path: "a.txt", Local: src, Free: true}); done.Path != "a (2).txt" {
		t.Errorf("added as %q", done.Path)
	}
}

func TestLocalOpsWindowsNames(t *testing.T) {
	r := synced(t, "a.txt", "Dir/x.txt")
	r.engine.GOOS = "windows"
	r.cut()
	for _, n := range []string{"a:b.txt", "con.txt", "what?.txt", "end."} {
		r.refused(LocalOp{Op: "move", Path: "a.txt", To: n}, OpNameInvalid)
	}
	r.refused(LocalOp{Op: "move", Path: "a.txt", To: "dir"}, OpNameTaken)
	// Another case of the same name is a rename, not a taken name.
	r.move("a.txt", "A.txt")
	r.back()
	r.run()
	r.same(map[string]string{"A.txt": "body of a.txt", "Dir/x.txt": "body of Dir/x.txt"})
	r.settled()
}

// An item that has another name here than there keeps its pairing.
func TestMoveOfItemsWithAnotherNameHere(t *testing.T) {
	r := newRig(t)
	r.engine.GOOS = "windows"
	r.writeRemote("D/what?.txt", "body")
	r.writeRemote("D/In./x.txt", "deep")
	r.run()
	id, deep := r.srv.id("D/what?.txt"), r.srv.id("D/In./x.txt")
	r.cut()
	r.move("D/what?.txt", "what?.txt")
	r.move("D", "E")
	r.back()
	r.run()
	if r.srv.id("what?.txt") != id || r.srv.id("E/In./x.txt") != deep || r.srv.uploads+r.srv.downloads != 2 {
		t.Errorf("server %v, %d up, %d down", r.far(), r.srv.uploads, r.srv.downloads)
	}
	names, _ := r.engine.Store.LoadNames("p1")
	if names["what?.txt"] == "" || names["E/In."] == "" || len(names) != 2 {
		t.Errorf("pairings: %v", names)
	}
	r.settled()
}

// ── who may ───────────────────────────────────────────────────────────────

// ⭐ Access withdrawn: nothing is sent, nothing is deleted here, and the pair
// says that it is not to be shown.
func TestWithdrawnAccessSendsNothing(t *testing.T) {
	r := synced(t, "a.txt", "b.txt")
	r.cut()
	r.move("a.txt", "c.txt")
	r.writeLocal("b.txt", "mine")
	r.srv.listErr = map[string]error{"": fmt.Errorf("%w: HTTP 403", ErrRefused)}
	if _, err := r.engine.Run(context.Background()); !errors.Is(err, ErrRefused) {
		t.Fatalf("run: %v", err)
	}
	if !r.engine.Store.LoadAccess("p1").Refused {
		t.Error("not written down")
	}
	if len(r.srv.moves) != 0 || r.srv.uploads != 0 || r.readLocal("c.txt") != "body of a.txt" || r.readLocal("b.txt") != "mine" {
		t.Error("something was sent, or taken away here")
	}
	r.refused(LocalOp{Op: "move", Path: "c.txt", To: "d.txt"}, OpRefused)
	r.back()
	r.run()
	if r.engine.Store.LoadAccess("p1").Refused {
		t.Error("still refused after access came back")
	}
	r.same(map[string]string{"c.txt": "body of a.txt", "b.txt": "mine"})
}

// A pair id is given again: another account's moves are not this one's.
func TestIntentsBelongToTheirPair(t *testing.T) {
	r := synced(t, "a.txt")
	r.cut()
	r.move("a.txt", "b.txt")
	other := r.engine.Pair
	other.Account = "somebody else"
	if st, err := r.engine.Store.loadOps(other); err != nil || len(st.Intents) != 0 {
		t.Errorf("another account got %v (%v)", st.Intents, err)
	}
	if err := r.engine.Store.SavePairs([]Pair{r.engine.Pair}); err != nil {
		t.Fatal(err)
	}
	if err := r.engine.Store.RemovePair("p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.engine.Store.opsPath("p1")); !os.IsNotExist(err) {
		t.Errorf("the list outlived its pair: %v", err)
	}
}

// ── the list ──────────────────────────────────────────────────────────────

func TestPendingList(t *testing.T) {
	r := newRig(t)
	r.writeLocal("before.txt", "x")
	r.wantPending() // the first sync has not ended: no list
	r.writeRemote("a.txt", "a")
	r.writeRemote("Gone/x.txt", "x")
	r.writeRemote("Gone/y.txt", "y")
	r.run()
	r.wantPending()
	r.cut()
	r.writeLocal("a.txt", "edited")
	r.writeLocal("New/In/n.txt", "n")
	r.do(LocalOp{Op: "mkdir", Path: "Empty"})
	r.remove("Gone")
	r.wantPending("changed a.txt", "new New/In/n.txt", "new Empty", "remove Gone")
	r.back()
	r.run()
	r.wantPending()
	r.same(map[string]string{"a.txt": "edited", "before.txt": "x", "New/In/n.txt": "n"})
	if !r.srv.dirs["Empty"] {
		t.Error("the empty folder did not arrive")
	}
}

func TestAddAFolder(t *testing.T) {
	r := synced(t, "a.txt")
	r.cut()
	src := filepath.Join(t.TempDir(), "Project")
	for _, f := range []string{"one.txt", "In/two.txt", ".DS_Store"} {
		p := filepath.Join(src, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.do(LocalOp{Op: "add", Path: "Project", Local: src})
	r.back()
	r.run()
	r.same(map[string]string{"a.txt": "body of a.txt", "Project/one.txt": "one.txt", "Project/In/two.txt": "In/two.txt"})
	r.refused(LocalOp{Op: "add", Path: "Copy", Local: r.dir}, OpNameInvalid)
}

func TestFilePairOps(t *testing.T) {
	r := newRig(t)
	r.writeRemote("Dir/a.txt", "a")
	r.engine.Pair = Pair{ID: "p1", Local: filepath.Join(r.dir, "a.txt"), Remote: "docs://work/Dir/a.txt", File: true}
	r.run()
	r.cut()
	if got := r.do(LocalOp{Op: "remove"}).Local; got != r.engine.Pair.Local {
		t.Errorf("remove answered %q", got)
	}
	if _, err := r.engine.Store.Do(context.Background(), r.engine.Pair, LocalOp{Op: "move", Path: "", To: "b.txt"}, ""); err == nil {
		t.Error("a single kept file was renamed")
	}
	if err := os.WriteFile(r.engine.Pair.Local, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.wantPending("changed")
}

// A Files On-Demand folder holds one folder per storage, and what is done in
// it without the server is done in the storage's.
func TestOfflineOpsInAnOnDemandFolder(t *testing.T) {
	r := synced(t)
	st, root := r.engine.Store, t.TempDir()
	in := filepath.Join(root, "docs")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "in.txt")
	for _, f := range []string{outside, filepath.Join(in, "a.txt")} {
		if err := os.WriteFile(f, []byte(strings.Repeat("x", 9000)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := r.engine.Pair
	p.ID, p.Local, p.Remote, p.OnDemand = "od", root, "docs://", true
	do := func(op LocalOp) (LocalOpDone, error) { return st.Do(context.Background(), p, op, runtime.GOOS) }

	var refused *LocalOpError
	if _, err := do(LocalOp{Op: "move", Path: "a.txt", To: "b.txt"}); !errors.As(err, &refused) || refused.Code != OpFailed {
		t.Errorf("a move nobody hears of: %v", err)
	}
	lk, err := st.LockPair(p.ID) // as the filex that shows the folder does
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	for _, op := range []LocalOp{
		{Op: "mkdir", Path: "New"},
		{Op: "add", Path: "New/in.txt", Local: outside},
		{Op: "move", Path: "a.txt", To: "New/b.txt"},
	} {
		if done, err := do(op); err != nil || !within(done.Local, in) {
			t.Errorf("%+v: %+v %v", op, done, err)
		}
	}
	if done, err := do(LocalOp{Op: "remove", Path: "New/b.txt"}); err != nil || done.Local != filepath.Join(in, "New", "b.txt") {
		t.Errorf("%+v %v", done, err)
	}
	for _, f := range []string{"New/in.txt", "New/b.txt"} {
		if _, err := os.Stat(filepath.Join(in, f)); err != nil {
			t.Error(err)
		}
	}
	beside, err := os.ReadDir(root)
	if err != nil || len(beside) != 1 {
		t.Errorf("beside the storage: %v %v", beside, err)
	}
}
