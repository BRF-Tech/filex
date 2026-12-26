package writehook

import (
	"context"
	"errors"
	"testing"
	"time"
)

func short(t *testing.T) {
	old := TurnWait
	TurnWait = 30 * time.Millisecond
	t.Cleanup(func() { TurnWait = old })
}

func TestTurn_OneWriterOfAFile(t *testing.T) {
	short(t)
	ctx := context.Background()
	done, err := Overwrite(ctx, 1, "a/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	const same = "/a/b.txt" // the same file, spelled otherwise
	for name, take := range map[string]func() (func(), error){
		"Overwrite": func() (func(), error) { return Overwrite(ctx, 1, same) },
		"Turn":      func() (func(), error) { return Turn(ctx, 1, same) },
		"Accept":    func() (func(), error) { return Accept(ctx, 1, same) },
		"Land":      func() (func(), error) { return Land(ctx, 1, same) },
	} {
		free, err := take()
		if !errors.Is(err, ErrBusy) {
			t.Errorf("%s of a file being written: %v", name, err)
		}
		free()
	}
	for _, other := range []struct {
		storage int64
		rel     string
	}{{2, "a/b.txt"}, {1, "a/c.txt"}} {
		free, err := Overwrite(ctx, other.storage, other.rel)
		if err != nil {
			t.Errorf("another file waited: %v", err)
		}
		free()
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Turn(gone, 1, "a/b.txt"); !errors.Is(err, context.Canceled) {
		t.Errorf("a caller that left: %v", err)
	}
	done()
	done()
	again, err := Overwrite(ctx, 1, "a/b.txt")
	if err != nil {
		t.Fatalf("the turn was not given back: %v", err)
	}
	again()
	if keeping.Len()+landing.Len() != 0 {
		t.Error("turns are kept after everybody left")
	}
}

// An upload is accepted while the one before it is still landing, however
// long that takes; two are not accepted at once.
func TestTurn_AcceptingDoesNotWaitForATransfer(t *testing.T) {
	short(t)
	ctx := context.Background()
	landed, err := Land(ctx, 1, "big.iso")
	if err != nil {
		t.Fatal(err)
	}
	defer landed()
	accepted, err := Accept(ctx, 1, "big.iso")
	if err != nil {
		t.Fatalf("Accept waited for the transfer: %v", err)
	}
	defer accepted()
	if _, err := Accept(ctx, 1, "big.iso"); !errors.Is(err, ErrBusy) {
		t.Errorf("two accepted at once: %v", err)
	}
}

// A refusal of the guard gives the turn back.
func TestOverwrite_ARefusalLeavesNoTurnBehind(t *testing.T) {
	refused := errors.New("no")
	ConfigureOverwriteGuard(func(context.Context, int64, string) error { return refused })
	defer ConfigureOverwriteGuard(nil)
	done, err := Overwrite(context.Background(), 1, "a")
	if !errors.Is(err, refused) {
		t.Fatal(err)
	}
	done()
	if keeping.Len()+landing.Len() != 0 {
		t.Error("the turn was kept")
	}
}

// A write's condition is asked once the write before it is over, and before
// the guard; one that does not hold gives the turn back.
func TestOverwrite_ItsConditionIsAskedInTheTurn(t *testing.T) {
	ctx := context.Background()
	var guarded bool
	ConfigureOverwriteGuard(func(context.Context, int64, string) error { guarded = true; return nil })
	defer ConfigureOverwriteGuard(nil)
	changed := errors.New("changed")
	for name, take := range map[string]func(context.Context, int64, string, ...Still) (func(), error){
		"Overwrite": Overwrite, "Accept": Accept,
	} {
		first, err := Turn(ctx, 1, "a")
		if err != nil {
			t.Fatal(err)
		}
		is, answered := "v1", make(chan error, 1)
		go func() {
			done, err := take(ctx, 1, "a", func(context.Context) error {
				if is != "v1" {
					return changed
				}
				return nil
			})
			done()
			answered <- err
		}()
		time.Sleep(20 * time.Millisecond)
		is = "v2"
		guarded = false
		first()
		if err := <-answered; !errors.Is(err, changed) {
			t.Errorf("%s: %v", name, err)
		}
		if guarded {
			t.Errorf("%s: a version was taken for a write that did not happen", name)
		}
	}
	if keeping.Len()+landing.Len() != 0 {
		t.Error("a turn was kept")
	}
}

// A change that puts something at a name excludes the writers of that name and
// every other change of names, and lets everything go again.
func TestOnto_TheNameIsNobodyElses(t *testing.T) {
	short(t)
	ctx := context.Background()
	done, err := Onto(ctx, time.Second, 1, "b.txt", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	const wait = 30 * time.Millisecond
	for name, take := range map[string]func() (func(), error){
		"a write of the destination":     func() (func(), error) { return Overwrite(ctx, 1, "/b.txt") },
		"another change of it":           func() (func(), error) { return Names(ctx, wait, 1, "/b.txt") },
		"another change of the source":   func() (func(), error) { return Names(ctx, wait, 1, "a.txt") },
		"something else put at the name": func() (func(), error) { return Onto(ctx, wait, 1, "b.txt", "c.txt") },
		"the source as a destination":    func() (func(), error) { return Onto(ctx, wait, 1, "a.txt", "c.txt") },
	} {
		free, err := take()
		if !errors.Is(err, ErrBusy) {
			t.Errorf("%s: %v", name, err)
		}
		free()
	}
	for name, take := range map[string]func() (func(), error){
		"another name":        func() (func(), error) { return Onto(ctx, wait, 1, "d.txt", "c.txt") },
		"another storage":     func() (func(), error) { return Onto(ctx, wait, 2, "b.txt", "a.txt") },
		"a write of a source": func() (func(), error) { return Turn(ctx, 1, "a.txt") },
	} {
		free, err := take()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		free()
	}
	done()
	done() // letting go twice takes nothing from the next one
	free, err := Onto(ctx, wait, 1, "b.txt", "a.txt")
	if err != nil {
		t.Fatalf("after it was let go: %v", err)
	}
	free()
}

// A caller that left is told so, and one that got only half lets it go.
func TestOnto_GivesUpWhole(t *testing.T) {
	short(t)
	named, err := Names(context.Background(), time.Second, 1, "b.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer named()
	if _, err := Onto(context.Background(), 30*time.Millisecond, 1, "b.txt"); !errors.Is(err, ErrBusy) {
		t.Fatalf("onto a name that is being changed: %v", err)
	}
	free, err := Turn(context.Background(), 1, "b.txt")
	if err != nil {
		t.Fatalf("the write turn was left behind: %v", err)
	}
	free()
	gone, leave := context.WithCancel(context.Background())
	leave()
	if _, err := Onto(gone, time.Second, 1, "b.txt"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a caller that left: %v", err)
	}
}
