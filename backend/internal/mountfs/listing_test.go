package mountfs

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
)

// Looking at one file after the other lists a large folder once.
func TestStat_ListsALargeFolderOnce(t *testing.T) {
	r := newRig(t)
	if err := os.MkdirAll(r.disk("many"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range large {
		if err := os.WriteFile(r.disk(fmt.Sprintf("many/%d.txt", i)), []byte("text"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := r.fs(func(c *Config) { c.AttrTTL = time.Minute })
	listed := 0
	for _, a := range r.asked(func() {
		for i := range 20 {
			if st, err := f.Stat(bg, fmt.Sprintf("/many/%d.txt", i)); err != nil || st.Size != 4 {
				t.Errorf("%d: %v %v", i, st, err)
			}
		}
	}) {
		if strings.Contains(a, " index") {
			listed++
		}
	}
	want := 1
	if e2etest.HidesNames() {
		want = 2 // and the folder above, to find it by its name
	}
	if listed != want {
		t.Errorf("listed %d times", listed)
	}
	// A name it does not have is asked for: somebody may just have made it
	if _, err := f.Stat(bg, "/many/new.txt"); Classify(err) != ErrNotFound {
		t.Error(err)
	}
	r.save("many/new.txt", "new")
	if st, err := f.Stat(bg, "/many/new.txt"); err != nil || st.Size != 3 {
		t.Errorf("a new one: %v %v", st, err)
	}
}

func TestAttrs_AFolderOfAnySizeIsRemembered(t *testing.T) {
	f := newRig(t).fs(nil)
	for i := range 20000 {
		f.putAttr(f.revision(), fmt.Sprintf("/a/%d", i), &cliclient.Stat{Name: fmt.Sprint(i)}, nil)
	}
	if _, ok := f.cachedAttr("/a/0"); !ok {
		t.Error("the first is forgotten")
	}
	f.mu.Lock()
	for p, e := range f.attrs {
		e.at = e.at.Add(-time.Hour)
		f.attrs[p] = e
	}
	f.attrsFull = 0
	f.mu.Unlock()
	f.putAttr(f.revision(), "/b", &cliclient.Stat{Name: "b"}, nil)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.attrs) > 2 {
		t.Errorf("%d that are out of date stay", len(f.attrs))
	}
}

// What is not uploaded yet is in its folder all the same, as it is here.
func TestReadDir_HasWhatIsNotUploadedYet(t *testing.T) {
	r := newRig(t)
	r.save("plan.txt", "old")
	f := r.fs(nil)
	made, err := f.CreateFile(bg, "/new.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	write(t, made, "made here", 0)
	changed := open(t, f, "plan.txt", os.O_RDWR)
	write(t, changed, "longer than before", 0)
	list := func() string {
		out, err := f.ReadDir(bg, "/")
		if err != nil {
			t.Fatal(err)
		}
		s := ""
		for _, st := range out {
			s += fmt.Sprintf("%s %d\n", st.Name, st.Size)
		}
		return s
	}
	same(t, "before", list(), "new.txt 9\nplan.txt 18\n")
	if err := made.Close(bg); err != nil {
		t.Fatal(err)
	}
	if err := changed.Close(bg); err != nil {
		t.Fatal(err)
	}
	same(t, "after", list(), "new.txt 9\nplan.txt 18\n")
	gone, err := f.CreateFile(bg, "/gone.txt", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Remove(bg, "/gone.txt"); err != nil {
		t.Fatal(err)
	}
	same(t, "deleted while it is open", list(), "new.txt 9\nplan.txt 18\n")
	_ = gone.Close(bg)
}
