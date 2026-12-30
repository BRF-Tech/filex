package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/readableplace"
)

func placeIs(t *testing.T, held *readableplace.Error, plain bool) {
	t.Helper()
	wasPlace, wasPlain := checkPlaceOf, plainOnDrive
	t.Cleanup(func() { checkPlaceOf, plainOnDrive = wasPlace, wasPlain })
	checkPlaceOf = func(p filesync.Pair) error {
		if held == nil {
			return nil
		}
		e := *held
		e.Path = p.Local
		return &e
	}
	plainOnDrive = func(context.Context, string) bool { return plain }
}

// `filex client upload` warns in one line, and uploads.
func TestClientUpload_WarnsOfAnEncryptedSource(t *testing.T) {
	file := filepath.Join(t.TempDir(), "Plan.txt")
	require.NoError(t, os.WriteFile(file, []byte("4711"), 0o600))
	for name, c := range map[string]struct {
		held  *readableplace.Error
		plain bool // the drive says it is an ordinary file
		to    string
		want  string
	}{
		"an ordinary file":            {nil, false, "docs://open", ""},
		"a drive":                     {&readableplace.Error{Kind: readableplace.Drive}, false, "docs://open", " is on a filex drive"},
		"an ordinary file of a drive": {&readableplace.Error{Kind: readableplace.Drive}, true, "docs://open", ""},
		"into an encrypted folder":    {&readableplace.Error{Kind: readableplace.Drive}, false, "docs://sealed", ""},
		"to a new name in one":        {&readableplace.Error{Kind: readableplace.Drive}, false, "docs://sealed/new", ""},
		"a server of this computer":   {&readableplace.Error{Kind: readableplace.Served}, false, "docs://open", " may be on a filex drive"},
		"a place nobody describes":    {&readableplace.Error{Kind: readableplace.Unknown}, false, "docs://open", " may be on a filex drive"},
	} {
		t.Run(name, func(t *testing.T) {
			placeIs(t, c.held, c.plain)
			uploaded := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					uploaded++
					_, _ = w.Write([]byte(`{}`))
					return
				}
				switch p := r.URL.Query().Get("path"); {
				case strings.HasSuffix(p, "/new"):
					http.Error(w, `{}`, http.StatusNotFound)
				case strings.Contains(p, "sealed"):
					_, _ = w.Write([]byte(`{"files":[],"e2e":true,"e2e_root":"docs://sealed"}`))
				default:
					_, _ = w.Write([]byte(`{"files":[]}`))
				}
			}))
			defer srv.Close()

			cmd := clientCmd()
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SetArgs([]string{"--url", srv.URL, "--token", "t", "upload", file, c.to})
			require.NoError(t, cmd.Execute(), errOut.String())
			require.NotZero(t, uploaded)
			if c.want == "" {
				require.NotContains(t, errOut.String(), "warning:")
				return
			}
			require.Equal(t, 1, strings.Count(errOut.String(), "\n"), errOut.String())
			require.Contains(t, errOut.String(), "warning: "+file+c.want)
			require.NotContains(t, out.String(), "warning:")
		})
	}
}

// What the desktop app asks before it adds or moves a folder.
func TestSyncCheckFolder(t *testing.T) {
	ask := func() folderAnswer {
		t.Helper()
		cmd := syncCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs([]string{"check-folder", "--json", "--lang", "tr", "--", t.TempDir()})
		require.NoError(t, cmd.Execute())
		var ans folderAnswer
		require.NoError(t, json.Unmarshal(out.Bytes(), &ans), out.String())
		return ans
	}
	placeIs(t, nil, false)
	require.Equal(t, folderAnswer{OK: true}, ask())
	for kind, code := range map[readableplace.Kind]string{
		readableplace.Drive: "pass.on_drive", readableplace.Served: "pass.place_served", readableplace.Unknown: "pass.place_unknown",
	} {
		placeIs(t, &readableplace.Error{Kind: kind}, false)
		ans := ask()
		require.False(t, ans.OK)
		require.Equal(t, code, ans.Code)
		require.Equal(t, kind != readableplace.Drive, ans.CanAllow)
		require.Contains(t, ans.Message, "Eşitlenmedi: ")
		require.Contains(t, ans.Message, ans.Path)
	}
}
