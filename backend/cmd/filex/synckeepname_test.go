package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/filesync"
)

func TestSyncKeepName(t *testing.T) {
	dir, st := syncEnv(t)
	const uid = "01234567-aaaa-bbbb-cccc-0123456789ab"
	const home = "docs://users/" + uid
	mirror := filepath.Join(dir, uid)
	listing := `{"files":[]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/capabilities":
			fmt.Fprintf(w, `{"home_folder":%q}`, home)
		case "/api/auth/me":
			fmt.Fprint(w, `{"user":{"display_name":"Ada"}}`)
		default:
			if listing == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			fmt.Fprint(w, listing)
		}
	}))
	defer server.Close()
	t.Setenv("FILEX_URL", server.URL)
	t.Setenv("FILEX_TOKEN", "fixture")
	check := func(why, want string) {
		t.Helper()
		err, out, _ := runSync(t, context.Background(), "keep-name", "--", mirror, home)
		if err != nil || strings.TrimSpace(out) != fmt.Sprintf("%q", want) {
			t.Fatalf("%s: got %q (%v), want %q", why, out, err, want)
		}
	}
	check("nothing here yet", "Ada")

	// The 0.69 regression: Keep, "Keep online only" leaving the folder,
	// Keep again. The folder the first pair left is this folder's, the same
	// one the engine would take over in a parent pair: it is used again, not
	// passed over for "Ada (01234567)" and a second download beside it.
	ada := filepath.Join(dir, "Ada")
	if err := os.Mkdir(ada, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ada, "notes.md"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("a folder an earlier pairing left", "Ada")

	// A folder another pair holds is not this folder's to take.
	p, err := st.AddPair(filesync.Pair{Local: ada, Remote: "docs://elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	check("a folder a pair holds", "Ada (01234567)")
	if err := st.RemovePair(p.ID); err != nil {
		t.Fatal(err)
	}
	inner, err := st.AddPair(filesync.Pair{Local: filepath.Join(ada, "inner"), Remote: "docs://inner"})
	if err != nil {
		t.Fatal(err)
	}
	check("a folder holding a pair", "Ada (01234567)")
	if err := st.RemovePair(inner.ID); err != nil {
		t.Fatal(err)
	}
	check("the pairs gone again", "Ada")

	// A server item of the name keeps it, here as in the engine.
	listing = `{"files":[{"basename":"Ada","type":"dir"}]}`
	check("a server item of the name", "Ada (01234567)")
	listing = ""
	check("a server folder that cannot be listed", "")
	listing = `{"files":[]}`

	// A file of the name is not a folder to take over.
	if err := os.RemoveAll(ada); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ada, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	check("a file of the name", "Ada (01234567)")

	// A mirror made before 0.69 keeps the uid.
	if err := os.Mkdir(mirror, 0o755); err != nil {
		t.Fatal(err)
	}
	check("the uid's mirror already here", "")
}
