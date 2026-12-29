package filesync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOnDemandPairNesting(t *testing.T) {
	base := t.TempDir()
	s := &Store{Dir: filepath.Join(base, "state")}
	root := filepath.Join(base, "filex")
	kept := filepath.Join(root, "docs", "kept")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	// A kept folder from before, then the on-demand root around it: fine.
	if _, err := s.AddPair(Pair{Local: kept, Remote: "docs://kept"}); err != nil {
		t.Fatal(err)
	}
	od, err := s.AddPair(Pair{Local: root, Remote: "docs://", OnDemand: true})
	if err != nil {
		t.Fatalf("on-demand root around a kept folder: %v", err)
	}
	// A new kept folder inside it: refused (pin there instead).
	if _, err := s.AddPair(Pair{Local: filepath.Join(root, "docs", "new"), Remote: "docs://new"}); !errors.Is(err, ErrInsideOnDemand) {
		t.Fatalf("kept folder inside an on-demand root: %v", err)
	}
	// A second on-demand root over the first, or inside a kept folder.
	if _, err := s.AddPair(Pair{Local: filepath.Join(root, "docs"), Remote: "other://", OnDemand: true}); err == nil {
		t.Fatal("an on-demand root inside another was accepted")
	}
	if _, err := s.AddPair(Pair{Local: filepath.Join(kept, "x"), Remote: "third://", OnDemand: true}); err == nil {
		t.Fatal("an on-demand root inside a kept folder was accepted")
	}
	if _, err := s.AddPair(Pair{Local: filepath.Join(base, "elsewhere"), Remote: "docs://sub", OnDemand: true}); err == nil {
		t.Fatal("an on-demand pair of a sub-folder was accepted (it shows a whole storage)")
	}
	// Moving: the on-demand root cannot move yet; nothing moves into it.
	dest := filepath.Join(base, "moved")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MovePairLocal(od.ID, dest); err == nil {
		t.Fatal("an on-demand root was moved")
	}
	inside := filepath.Join(root, "docs", "kept2")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	other, err := s.AddPair(Pair{Local: filepath.Join(base, "outside"), Remote: "docs://outside"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MovePairLocal(other.ID, inside); !errors.Is(err, ErrInsideOnDemand) {
		t.Fatalf("kept folder moved into an on-demand root: %v", err)
	}
	pairs, err := s.LoadPairs()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range pairs {
		if p.OnDemand {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d on-demand pairs saved, want 1", n)
	}
}

func TestWithin(t *testing.T) {
	sep := string(os.PathSeparator)
	for _, c := range []struct {
		in, out string
		want    bool
	}{
		{"a" + sep + "b", "a", true},
		{"a", "a", true},
		{"ab", "a", false},
		{"a", "a" + sep + "b", false},
		{"A" + sep + "b", "a", true},
	} {
		if got := within(c.in, c.out); got != c.want {
			t.Errorf("within(%q, %q) = %v", c.in, c.out, got)
		}
	}
}

func TestSetOnDemandBy(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	root := t.TempDir()
	p, err := st.AddPair(Pair{Local: root, Remote: "adapter://", OnDemand: true, OnDemandBy: "nsis"})
	if err != nil {
		t.Fatal(err)
	}
	if p.OnDemandBy != "nsis" {
		t.Fatalf("owner not kept: %+v", p)
	}
	if _, err := st.SetOnDemandBy(p.ID, "msstore"); err != nil {
		t.Fatal(err)
	}
	pairs, _ := st.LoadPairs()
	if len(pairs) != 1 || pairs[0].OnDemandBy != "msstore" {
		t.Fatalf("owner not saved: %+v", pairs)
	}
	q, err := st.AddPair(Pair{Local: t.TempDir(), Remote: "docs://x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetOnDemandBy(q.ID, "nsis"); err == nil {
		t.Fatal("an ordinary pair got an Explorer owner")
	}
}

// A watcher that runs for another folder reads a new pair at once. While its
// maker still works on it (Files On-Demand registers the folder with
// Explorer), the pair's lock says so, from before the pair can be read (#214).
func TestAddPairHeld(t *testing.T) {
	st := &Store{Dir: t.TempDir()}
	folder := t.TempDir()
	p, lk, err := st.AddPairHeld(Pair{Local: folder, Remote: "docs://", OnDemand: true})
	if err != nil {
		t.Fatal(err)
	}
	pairs, err := st.LoadPairs()
	if err != nil || len(pairs) != 1 || pairs[0].ID != p.ID {
		t.Fatalf("pairs = %+v, %v", pairs, err)
	}
	if _, err := st.LockPair(p.ID); !errors.Is(err, ErrPairBusy) {
		t.Fatalf("lock while it is being made: %v; want ErrPairBusy", err)
	}
	lk.Release()
	again, err := st.LockPair(p.ID)
	if err != nil {
		t.Fatalf("lock once it is made: %v", err)
	}
	again.Release()

	seen := -1
	if _, err := st.addPair(Pair{Local: t.TempDir(), Remote: "other://", OnDemand: true}, func(string) error {
		now, err := st.LoadPairs()
		seen = len(now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if seen != 1 {
		t.Errorf("%d pairs were there when the second was locked; want 1, not itself", seen)
	}

	if _, lk, err := st.AddPairHeld(Pair{Local: folder, Remote: "third://", OnDemand: true}); err == nil || lk != nil {
		t.Errorf("an overlapping folder: lock %v, error %v; want no lock and an error", lk, err)
	}
}
