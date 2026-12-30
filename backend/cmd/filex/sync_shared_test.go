package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
)

// What a program does with a file while it is on its way to the server is
// allowed at once, and the server never has half a file or two mixed ones: the
// next pass brings it what is here then.
func TestAFileIsTheirsWhileItIsUploaded(t *testing.T) {
	first, next := mountrig.Pattern("first", 5<<20), mountrig.Pattern("next!", 5<<20)
	write := func(t *testing.T, p, content string) {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Error(err)
		}
	}
	for name, c := range map[string]struct {
		do   func(t *testing.T, p string)
		want map[string]string // on the server in the end
	}{
		"renamed": {func(t *testing.T, p string) {
			if err := os.Rename(p, filepath.Join(filepath.Dir(p), "b.bin")); err != nil {
				t.Error(err)
			}
		}, map[string]string{"b.bin": first}},
		"deleted": {func(t *testing.T, p string) {
			if err := os.Remove(p); err != nil {
				t.Error(err)
			}
		}, map[string]string{}},
		"written over": {func(t *testing.T, p string) { write(t, p, next) }, map[string]string{"a.bin": next}},
		// The file is the same one, of the same size and date: its content alone
		// says that the parts do not belong together. (Larger than what is read
		// ahead: a small file goes up as it was, whole, and a change that hides
		// its date is not seen.)
		"written inside, with its date kept": {func(t *testing.T, p string) {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.Write([]byte(next))
			if err = errors.Join(err, f.Close(), os.Chtimes(p, fi.ModTime(), fi.ModTime())); err != nil {
				t.Error(err)
			}
		}, map[string]string{"a.bin": next}},
		"saved by a rename over it": {func(t *testing.T, p string) {
			write(t, p+".tmp", next)
			if err := os.Rename(p+".tmp", p); err != nil {
				t.Error(err)
			}
		}, map[string]string{"a.bin": next}},
		"saved by a rename away and one back": {func(t *testing.T, p string) {
			write(t, p+".tmp", next)
			for _, r := range [][2]string{{p, p + ".old"}, {p + ".tmp", p}} {
				if err := os.Rename(r[0], r[1]); err != nil {
					t.Error(err)
				}
			}
			if err := os.Remove(p + ".old"); err != nil {
				t.Error(err)
			}
		}, map[string]string{"a.bin": next}},
	} {
		for how, threshold := range map[string]int64{"in parts": 1, "in one request": -1} {
			t.Run(name+", "+how, func(t *testing.T) {
				rig := mountrig.New(t, mountrig.Options{Versions: true})
				client := rig.Client()
				client.StagedThreshold, client.ChunkSize = threshold, 1<<20
				dir := t.TempDir()
				e := &filesync.Engine{
					Pair:  filesync.Pair{ID: "p", Local: dir, Remote: "docs://"},
					API:   apiAdapter{c: client},
					Store: &filesync.Store{Dir: t.TempDir()},
				}
				pass := func() {
					t.Helper()
					if _, err := e.Run(t.Context()); err != nil {
						t.Logf("the pass: %v", err)
					}
				}
				pass()
				p := filepath.Join(dir, "a.bin")
				write(t, p, first)
				var once sync.Once
				rig.Hook(func(_ http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPut || r.Method == http.MethodPost && strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
						once.Do(func() { c.do(t, p) })
					}
					return false
				})
				pass()
				for _, n := range rig.Names() {
					if got := rig.OnServer(n); got != first && got != next {
						t.Errorf("%s on the server is neither version: %d bytes", n, len(got))
					}
				}
				rig.Hook(nil)
				pass()
				pass()
				if n := rig.Names(); len(n) != len(c.want) {
					t.Errorf("on the server: %q", n)
				}
				for n, want := range c.want {
					mountrig.Same(t, n, rig.OnServer(n), want)
				}
				if got, _ := os.ReadDir(dir); len(got) != len(c.want) {
					t.Errorf("here: %v", got)
				}
			})
		}
	}
}
