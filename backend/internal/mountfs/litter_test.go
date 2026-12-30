package mountfs

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/oslitter"
)

func put(t *testing.T, f *FS, p, content string) {
	t.Helper()
	ctx := context.Background()
	h, err := f.CreateFile(ctx, p, os.O_RDWR)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	if _, err := h.WriteAt(ctx, []byte(content), 0); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	if err := h.Close(ctx); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
}

func get(f *FS, p string) (string, error) {
	h, err := f.OpenFile(context.Background(), p, os.O_RDONLY)
	if err != nil {
		return "", err
	}
	defer func() { _ = h.Close(context.Background()) }()
	b := make([]byte, 4096)
	n, err := h.ReadAt(context.Background(), b, 0)
	if err == io.EOF {
		err = nil
	}
	return string(b[:n]), err
}

func listed(t *testing.T, f *FS, dir string) string {
	t.Helper()
	list, err := f.ReadDir(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, st := range list {
		names = append(names, st.Name)
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

// What the system writes for itself stays on this computer, whichever face
// writes it: this is what all of them stand on.
func TestTheSystemsOwnFilesStayHere(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.save("docs/plan.txt", v1)
	r.save("docs/desktop.ini", "theirs")
	f, other := r.fs(nil), r.fs(nil)
	if got := listed(t, f, "/docs"); got != "desktop.ini plan.txt" {
		t.Fatal(got)
	}
	for _, name := range []string{"/docs/.DS_Store", "/docs/Thumbs.db", "/docs/._plan.txt", "/" + oslitter.TrialPrefix + "1"} {
		put(t, f, name, "mine")
		if got, err := get(f, name); err != nil || got != "mine" {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if st, err := f.Stat(ctx, name); err != nil || st.Size != 4 || st.IsDir {
			t.Errorf("%s: %+v %v", name, st, err)
		}
		if _, err := other.Stat(ctx, name); Classify(err) != ErrNotFound {
			t.Errorf("%s: another computer has it (%v)", name, err)
		}
	}
	if got := listed(t, f, "/docs"); got != ".DS_Store ._plan.txt Thumbs.db desktop.ini plan.txt" {
		t.Errorf("listed: %s", got)
	}
	// Remembered listings are the server's still
	if got := listed(t, f, "/docs"); got != ".DS_Store ._plan.txt Thumbs.db desktop.ini plan.txt" {
		t.Errorf("listed again: %s", got)
	}
	if err := f.Rename(ctx, "/docs/._plan.txt", "/docs/._b.txt"); err != nil {
		t.Error(err)
	}
	if err := f.Remove(ctx, "/docs/Thumbs.db"); err != nil {
		t.Error(err)
	}
	if got := listed(t, f, "/docs"); got != ".DS_Store ._b.txt desktop.ini plan.txt" {
		t.Errorf("after a rename and a delete: %s", got)
	}
	// One the server has already is a file like any other
	h, err := f.OpenFile(ctx, "/docs/desktop.ini", os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteAt(ctx, []byte("changed"), 0); err != nil {
		t.Error(err)
	}
	if err := h.Close(ctx); err != nil {
		t.Error(err)
	}
	same(t, "desktop.ini", r.onServer("docs/desktop.ini"), "changed")
	// They go where their folder goes, and with it
	if err := f.Rename(ctx, "/docs", "/papers"); err != nil {
		t.Fatal(err)
	}
	if got, err := get(f, "/papers/.DS_Store"); err != nil || got != "mine" {
		t.Errorf("in the renamed folder: %q %v", got, err)
	}
	if got := strings.Join(r.names(), " "); got != "papers/desktop.ini papers/plan.txt" {
		t.Errorf("on the server: %s", got)
	}
	if err := f.Remove(ctx, "/papers"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Stat(ctx, "/papers/.DS_Store"); Classify(err) != ErrNotFound {
		t.Errorf("it outlived its folder: %v", err)
	}
}

// Between a person's name and one of the system's.
func TestARenameOutOfAndIntoTheSystemsNames(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.save("plan.txt", v1)
	r.save("theirs.txt", "theirs")
	f := r.fs(nil)
	_ = listed(t, f, "/")
	// Saved under one and renamed: it is the person's now
	put(t, f, "/._new", "a letter")
	if err := f.Rename(ctx, "/._new", "/letter.txt"); err != nil {
		t.Fatal(err)
	}
	same(t, "letter.txt", r.onServer("letter.txt"), "a letter")
	if _, err := f.Stat(ctx, "/._new"); Classify(err) != ErrNotFound {
		t.Errorf("it is still under its old name: %v", err)
	}
	put(t, f, "/._new", v2)
	if err := f.RenameNew(ctx, "/._new", "/plan.txt"); Classify(err) != ErrExists {
		t.Errorf("onto a name that is taken: %v", err)
	}
	if err := f.Rename(ctx, "/._new", "/plan.txt"); err != nil {
		t.Error(err)
	}
	same(t, "plan.txt", r.onServer("plan.txt"), v2)
	// Where the caller cannot say, one this mount has not shown is somebody else's
	put(t, f, "/._new", v2)
	r.save("fresh.txt", "fresh")
	if err := f.RenameShown(ctx, "/._new", "/fresh.txt"); Classify(err) != ErrExists {
		t.Errorf("onto a file nobody here has seen: %v", err)
	}
	same(t, "fresh.txt", r.onServer("fresh.txt"), "fresh")
	// A document must not become a file that is gone with the drive
	if err := f.Rename(ctx, "/theirs.txt", "/._theirs.txt"); Classify(err) != ErrDenied {
		t.Errorf("a document under a name of the system's: %v", err)
	}
	same(t, "theirs.txt", r.onServer("theirs.txt"), "theirs")
	// and a drive nobody may write to has none
	ro := r.fs(func(c *Config) { c.ReadOnly = true })
	if _, err := ro.CreateFile(ctx, "/.DS_Store", os.O_RDWR); Classify(err) != ErrReadOnlyFS {
		t.Errorf("read only: %v", err)
	}
}
