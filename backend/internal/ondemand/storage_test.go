package ondemand

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
)

func TestRootShowsStorages(t *testing.T) {
	g := newStorageRig(t)
	g.r.putKey("docs/report.txt", "r")
	g.r.putKey("docs/sub/deep.txt", "d")
	g.r.put("m.txt", "m")
	g.open("")
	eq(t, "storages", names(t, g.root), []string{"docs", "mem"})
	g.open("docs")
	g.open("mem")
	eq(t, "docs", g.read("docs/report.txt"), "r")
	eq(t, "mem", g.read("mem/m.txt"), "m")
	g.open("docs/sub")
	eq(t, "deep", g.read("docs/sub/deep.txt"), "d")
	g.rename("docs/report.txt", "docs/sub/report.txt")
	g.tick(true)
	if !hasKey(g.r, "docs/sub/report.txt") || hasKey(g.r, "docs/report.txt") {
		t.Fatal("move inside a storage did not reach the server")
	}
}

func hasKey(r *memRemote, key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.nodes[key]
	return ok
}

func TestStoragesNarrowed(t *testing.T) {
	g := newStorageRig(t, "docs")
	g.open("")
	eq(t, "only docs", names(t, g.root), []string{"docs"})
}

func TestStoragesCannotBeChanged(t *testing.T) {
	g := newStorageRig(t)
	g.r.putKey("docs/a.txt", "a")
	g.open("")
	g.open("docs")
	docs := &cloudfiles.Request{Path: g.path("docs"), Identity: g.state("docs").Identity}
	if err := g.p.Delete(context.Background(), docs, cloudfiles.DeleteInfo{}); !errors.Is(err, errStorageLevel) {
		t.Fatalf("delete of a storage: %v", err)
	}
	if err := g.p.Rename(context.Background(), docs, cloudfiles.RenameInfo{Target: g.path("documents"), SourceInScope: true, TargetInScope: true}); !errors.Is(err, errStorageLevel) {
		t.Fatalf("rename of a storage: %v", err)
	}
	a := &cloudfiles.Request{Path: g.path("docs/a.txt"), Identity: g.state("docs/a.txt").Identity}
	if err := g.p.Rename(context.Background(), a, cloudfiles.RenameInfo{Target: g.path("a.txt"), SourceInScope: true, TargetInScope: true}); !errors.Is(err, errStorageLevel) {
		t.Fatalf("move beside the storages: %v", err)
	}
}

func TestKeptFolderLayoutIsAdopted(t *testing.T) {
	g := newStorageRig(t)
	g.r.putKey("docs/kept/a.txt", "kept on the server")
	g.r.putKey("docs/other.txt", "other")
	// Before on-demand: the filex folder held <root>/docs/kept as a kept
	// (classic) pair, and a stray file beside the storages.
	if err := os.MkdirAll(g.path("docs/kept"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.path("docs/kept/a.txt"), []byte("kept here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.path("stray.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(g.path("stray.txt"), old, old)
	kept := g.path("docs/kept")
	g.p.Skip = func(path string) bool { return path == kept || strings.HasPrefix(path, kept+string(os.PathSeparator)) }
	g.open("")
	g.tick(false)
	g.tick(false)
	eq(t, "docs adopted", g.state("docs").Placeholder, true)
	eq(t, "docs", names(t, g.path("docs")), []string{"kept", "other.txt"})
	eq(t, "kept pair untouched", g.state("docs/kept").Placeholder, false)
	eq(t, "kept file untouched", string(mustRead(t, g.path("docs/kept/a.txt"))), "kept here")
	srv, _ := getKey(g.r, "docs/kept/a.txt")
	eq(t, "kept file not uploaded by on-demand", srv, "kept on the server")
	if hasKey(g.r, "stray.txt") || hasKey(g.r, "stray.txt://") {
		t.Fatal("a file beside the storages went to the server")
	}
	n := 0
	for _, e := range g.events {
		if e.Code == "ondemand.beside_storages" {
			n++
		}
	}
	eq(t, "stray reported once", n, 1)
	eq(t, "other reads", g.read("docs/other.txt"), "other")
}

func getKey(r *memRemote, key string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, ok := r.nodes[key]
	if !ok || n.dir {
		return "", ok
	}
	return string(n.data), true
}

func TestRemoveTreeNeverListsAFolderNotListedHere(t *testing.T) {
	g := newRig(t)
	g.r.put("gone/inner/x.txt", "x")
	g.open("")
	g.open("gone")
	// gone/inner was never opened here; then the server drops all of it.
	g.r.del("gone")
	lists := g.r.count("list")
	g.p.fsRemove = nil // the provider's own removal
	if err := g.p.Refresh(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if g.exists("gone") {
		t.Fatal("a folder gone from the server stayed")
	}
	// root + gone listed by the refresh walk; never gone/inner.
	if got := g.r.count("list") - lists; got > 2 {
		t.Fatalf("refresh listed %d folders, want at most 2", got)
	}
}

// The list of what waits, at the root of the storages: what lies beside them
// is not sent, so it does not wait.
func TestWaitingInAStorage(t *testing.T) {
	g := newStorageRig(t, "docs")
	g.r.putKey("docs/a.txt", "a")
	g.open("")
	g.open("docs")
	for _, f := range []string{"docs/new.txt", "beside.txt"} {
		if err := os.WriteFile(g.path(f), []byte("n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := (&Provider{Root: g.root, P: g.f}).Waiting(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Remote != "docs://new.txt" || !got[0].New {
		t.Fatalf("waiting: %+v", got)
	}
}
