package cliclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// One request names at most fileLockTokens locks, and every lock is answered.
func TestRenewFileLocks_InPieces(t *testing.T) {
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tokens []string `json:"tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sizes = append(sizes, len(body.Tokens))
		if r.URL.Path == "/api/files/locks/release" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		out := []FileLockRenewal{}
		for _, token := range body.Tokens {
			out = append(out, FileLockRenewal{Token: token})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"locks": out})
	}))
	t.Cleanup(srv.Close)
	c := New(Conn{URL: srv.URL, Token: "t"})
	tokens := make([]string, fileLockTokens+1)
	for i := range tokens {
		tokens[i] = fmt.Sprint(i)
	}
	got, err := c.RenewFileLocks(context.Background(), tokens)
	require.NoError(t, err)
	require.Len(t, got, len(tokens))
	require.NoError(t, c.ReleaseFileLocks(context.Background(), tokens))
	require.Equal(t, []int{500, 1, 500, 1}, sizes)
}

func TestTakeFileLock_SaysWhoHasIt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusLocked)
		_, _ = w.Write([]byte(`{"error":"file_locked","message":"Ada is editing this file.","holder":{"name":"Ada","mine":false,"since":"2026-12-24T09:30:00Z"},"since":"2026-12-24T09:30:00Z"}`))
	}))
	t.Cleanup(srv.Close)
	_, err := New(Conn{URL: srv.URL, Token: "t"}).TakeFileLock(context.Background(), "docs://plan.docx", "ADA-PC", "id-1")
	var locked *FileLockedError
	require.ErrorAs(t, err, &locked)
	require.Equal(t, "Ada", locked.Holder.Name)
	require.Equal(t, 2026, locked.Holder.Since.Year())
	require.Equal(t, "Ada is editing this file.", locked.Error())
}

// A 423 of something else (a proxy, the storage) names nobody.
func TestTakeFileLock_AnotherLockedIsNobodyEditing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusLocked)
		_, _ = w.Write([]byte(`{"error":"maintenance","message":"Later."}`))
	}))
	t.Cleanup(srv.Close)
	_, err := New(Conn{URL: srv.URL, Token: "t"}).TakeFileLock(context.Background(), "docs://plan.docx", "", "")
	var locked *FileLockedError
	require.Error(t, err)
	require.False(t, errors.As(err, &locked))
	require.NotErrorIs(t, err, ErrNoFileLocks)
}

func TestConflictKept(t *testing.T) {
	var got []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]string{"at": r.Method + " " + r.URL.Path}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		w.WriteHeader(http.StatusNotFound) // an older server: no matter
	}))
	t.Cleanup(srv.Close)
	c := New(Conn{URL: srv.URL, Token: "t"})
	const name = "plan (conflict 2026-12-25 10.00).docx"
	for _, theirsIsCopy := range []bool{false, true} {
		c.ConflictKept(context.Background(), "docs://a/plan.docx", name, theirsIsCopy)
	}
	want := func(theirs string) map[string]string {
		return map[string]string{"at": "POST /api/files/conflict-copy", "path": "docs://a/plan.docx", "copy": name, "theirs": theirs}
	}
	require.Equal(t, []map[string]string{want("name"), want("copy")}, got)
}
