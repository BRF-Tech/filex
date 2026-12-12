package cliclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func ownFoldersServer(t *testing.T, caps, me string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/capabilities":
			_, _ = w.Write([]byte(caps))
		case "/api/auth/me":
			_, _ = w.Write([]byte(me))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return New(Conn{URL: srv.URL, Token: "t"})
}

func TestOwnFolders_TheServerTellsThemAndTheirOwners(t *testing.T) {
	c := ownFoldersServer(t,
		`{"home_folder":"docs://users/u1","home_folders":{"docs://users/u2":"Ayşe","docs://users/u3":"","bad":"x"}}`,
		`{"user":{"display_name":" ","username":"alice","email":"b@example.com"}}`)
	own, label, others, err := c.OwnFolders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if own != "docs://users/u1" || label != "alice" {
		t.Fatalf("own %q labelled %q", own, label)
	}
	if len(others) != 1 || others["docs://users/u2"] != "Ayşe" {
		t.Fatalf("others %v", others)
	}
}

func TestOwnFolders_AnOlderServerTellsNothing(t *testing.T) {
	c := ownFoldersServer(t, `{"caller_kind":"user"}`, `{"user":{"username":"alice"}}`)
	own, label, others, err := c.OwnFolders(context.Background())
	if err != nil || own != "" || label != "" || others != nil {
		t.Fatalf("got %q %q %v %v", own, label, others, err)
	}
}
