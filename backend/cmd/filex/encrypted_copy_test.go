package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt/enccopy"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// Copies of an encrypted folder taken from a whole filex over HTTP open with
// the folder's password (#641). The protocol servers have the same test in
// their own packages.

// kasaPair is a live server and a pair for main://, with an empty folder here.
func kasaPair(t *testing.T) (ls *liveServer, mirror string, sync func() string) {
	t.Helper()
	ls = newLiveServer(t)
	dir, st := syncEnv(t)
	t.Setenv("FILEX_URL", ls.srv.URL)
	t.Setenv("FILEX_TOKEN", ls.token)
	mirror = filepath.Join(dir, "mirror")
	_, err := st.AddPair(filesync.Pair{Local: mirror, Remote: "main://"})
	require.NoError(t, err)
	return ls, mirror, func() string {
		t.Helper()
		err, out, errOut := runSync(t, context.Background(), "run")
		require.NoError(t, err, out+errOut)
		return out
	}
}

func TestEncryptedFolderSyncedHereOpens(t *testing.T) {
	ls, mirror, sync := kasaPair(t)
	enccopy.Seed(t, filepath.Join(ls.root, "Kasa"))
	sync()
	enccopy.Opens(t, filepath.Join(mirror, "Kasa"))

	up, down := ls.uploads.Load(), ls.downloads.Load()
	sync()
	require.Equal(t, up, ls.uploads.Load(), "the pair is in step")
	require.LessOrEqual(t, ls.downloads.Load()-down, int64(1), "one question about the key file, nothing else")

	// A new password is a new key file; the copy follows it.
	key := filepath.Join(ls.root, "Kasa", syspath.E2EKeyFile)
	b, err := os.ReadFile(key)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(key, append(b, ' ', '\n'), 0o644))
	sync()
	got, err := os.ReadFile(filepath.Join(mirror, "Kasa", syspath.E2EKeyFile))
	require.NoError(t, err)
	require.Equal(t, string(b)+" \n", string(got))
}

// A folder encrypted on this computer goes up whole and is in step after it.
func TestEncryptedFolderSyncedUpOpensAndSettles(t *testing.T) {
	ls, mirror, sync := kasaPair(t)
	enccopy.Seed(t, filepath.Join(mirror, "Kasa"))
	sync()
	enccopy.Opens(t, filepath.Join(ls.root, "Kasa"))
	up := ls.uploads.Load()
	for range 2 {
		out := sync()
		require.NotContains(t, out, syspath.E2EKeyFile)
	}
	require.Equal(t, up, ls.uploads.Load(), "the key file is sent again on every pass")
	enccopy.Opens(t, filepath.Join(mirror, "Kasa"))
}

// zipOf saves the answer of one request as a .zip.
func zipOf(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", b)
	p := filepath.Join(t.TempDir(), "Kasa.zip")
	require.NoError(t, os.WriteFile(p, b, 0o644))
	return p
}

func (ls *liveServer) post(t *testing.T, path string, body, into any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, ls.srv.URL+path, bytes.NewReader(raw))
	if strings.HasPrefix(path, "/api/ai/") {
		req.Header.Set("X-Filex-Token", ls.apiToken)
	} else {
		req.Header.Set("Authorization", "Bearer "+ls.token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	require.Less(t, resp.StatusCode, 300, "%s: %s", path, b)
	require.NoError(t, json.Unmarshal(b, into))
}

func TestEncryptedFolderZippedOpens(t *testing.T) {
	ls := newLiveServer(t)
	enccopy.Seed(t, filepath.Join(ls.root, "Kasa"))

	t.Run("the web app's download", func(t *testing.T) {
		var mint struct{ URL string }
		ls.post(t, "/api/files/archive/download", map[string]any{"paths": []string{"main://Kasa"}}, &mint)
		resp, err := http.Get(ls.srv.URL + mint.URL)
		require.NoError(t, err)
		enccopy.Opens(t, zipOf(t, resp))
	})
	t.Run("a shared folder", func(t *testing.T) {
		var made struct{ Share struct{ Token string } }
		ls.post(t, "/api/files/share", map[string]any{"path": "main://Kasa"}, &made)
		require.NotEmpty(t, made.Share.Token)
		resp, err := http.Get(ls.srv.URL + "/s/" + url.PathEscape(made.Share.Token) + "?zip=1")
		require.NoError(t, err)
		enccopy.Opens(t, zipOf(t, resp))
	})
	t.Run("an agent's zip", func(t *testing.T) {
		var made map[string]any
		ls.post(t, "/api/ai/zip", map[string]any{"sources": []string{"main://Kasa"}, "dest": "main://out/Kasa.zip"}, &made)
		enccopy.Opens(t, filepath.Join(ls.root, "out", "Kasa.zip"))
	})
}

// The trash holds the folder with its key, so what is restored opens.
func TestEncryptedFolderInTheTrashOpens(t *testing.T) {
	ls := newLiveServer(t)
	enccopy.Seed(t, filepath.Join(ls.root, "Kasa"))
	api := &cliclient.Client{BaseURL: ls.srv.URL, Token: ls.token, HTTP: ls.srv.Client()}
	_, err := api.Remove(context.Background(), "main://Kasa")
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Join(ls.root, "Kasa"))
	var held []string
	require.NoError(t, filepath.WalkDir(ls.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == syspath.E2EKeyFile {
			held = append(held, filepath.Dir(p))
		}
		return err
	}))
	require.Len(t, held, 1)
	enccopy.Opens(t, held[0])
}

// `filex client ls` is what a script walks. It lists for people, so it says
// what it left out, and the command it gives brings the file.
func TestClientLsNamesTheKeyFileItLeavesOut(t *testing.T) {
	ls := newLiveServer(t)
	enccopy.Seed(t, filepath.Join(ls.root, "Kasa"))
	syncEnv(t)
	run := func(args ...string) (string, string) {
		cmd := clientCmd()
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(append(args, "--url", ls.srv.URL, "--token", ls.token))
		require.NoError(t, cmd.Execute(), errOut.String())
		return out.String(), errOut.String()
	}
	out, said := run("ls", "main://Kasa")
	require.NotContains(t, out, syspath.E2EKeyFile)
	require.Contains(t, said, `filex client download "main://Kasa/`+syspath.E2EKeyFile+`"`)
	to := t.TempDir()
	run("download", "main://Kasa/"+syspath.E2EKeyFile, to)
	b, err := os.ReadFile(filepath.Join(to, syspath.E2EKeyFile))
	require.NoError(t, err)
	_, err = e2edecrypt.ParseMarker(b)
	require.NoError(t, err)
	_, said = run("ls", "main://")
	require.Empty(t, said)
}
