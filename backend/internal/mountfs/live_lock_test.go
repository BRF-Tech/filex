//go:build linux || windows

package mountfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Two real mounts: the document one has open for editing is one the other can
// read and not write, while Word's way of saving goes on as ever.
func TestLive_ADocumentEditedElsewhereOpensForReading(t *testing.T) {
	r := newRig(t)
	first, second := pattern("first", 9000), pattern("second", 9100)
	r.save("report.docx", first)
	var heard, others told
	ada := r.mounted(func(c *Config) { heard.to(c); c.Locks, c.Computer = LocksDocuments, "ADA-PC" })
	bora := r.mounted(func(c *Config) { others.to(c); c.Locks, c.Computer = LocksDocuments, "BORA-PC" })

	a := &person{t: t, at: ada, how: shapes[1]}
	defer a.closes()
	a.opens(first)
	doc := filepath.Join(bora, "report.docx")
	refused := func(when string) {
		t.Helper()
		f, err := os.OpenFile(doc, os.O_RDWR, 0)
		if err == nil {
			_ = f.Close()
		}
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s, opened for writing on the other computer: %v", when, err)
		}
	}
	refused("while it is open")
	same(t, "read on the other computer", mustRead(t, doc), first)

	a.saves(second)
	waitFor(t, "the save", func() bool { got, _ := r.holds("report.docx"); return got == second })
	refused("after a save")
	time.Sleep(1500 * time.Millisecond) // past a look at the open files
	refused("a moment later")
	same(t, "read after the save", mustRead(t, doc), second)

	if said := strings.Join(others.all(), "\n"); !strings.Contains(said, "you have it open for editing on ADA-PC") {
		t.Errorf("the other computer said %q", said)
	}
	if said := heard.all(); len(said) != 0 {
		t.Errorf("the first computer said %q", said)
	}
}
