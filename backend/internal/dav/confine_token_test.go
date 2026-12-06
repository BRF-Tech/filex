package dav

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// GitHub #151 (0.65): an API token limited to one folder (`root:` scope) is
// honored on /dav and held to that folder. Until 0.65 /dav refused such a
// token outright, because nothing here could enforce one; every grant set
// /dav asks now comes from protocolauth.Principal.ACL, bounded to the folder.
//
// The layout every test here uses, on storage "depo" (and "baska" beside it):
//
//	games/saves/slot1.srm   the folder the token is limited to: games/saves
//	games/other/x.txt       beside the way
//	games/readme.txt        on the way, not in the folder
//	secret.txt              at the storage root
//	baska: b.txt            another storage

type confinedDav struct {
	ha    *harness
	depo  *model.Storage
	root  string // depo's directory on disk
	user  string
	token string
}

func newConfinedDav(t *testing.T, scopes string) *confinedDav {
	t.Helper()
	ha := newHarness(t)
	depo := ha.addStorage(t, "depo", false, false)
	baska := ha.addStorage(t, "baska", false, false)
	root := storageDir(t, depo)
	for rel, body := range map[string]string{
		"games/saves/slot1.srm": "save-1",
		"games/other/x.txt":     "other",
		"games/readme.txt":      "readme",
		"secret.txt":            "secret",
	} {
		writeOnDisk(t, root, rel, body)
	}
	writeOnDisk(t, storageDir(t, baska), "b.txt", "baska")
	admin, err := ha.store.GetUserByEmail(context.Background(), ha.adminEmail)
	require.NoError(t, err)
	// An administrator's own token: the account reaches everything, so
	// whatever the client is refused below is the confinement's doing.
	return &confinedDav{ha: ha, depo: depo, root: root, user: ha.adminEmail, token: ha.mintToken(t, admin.ID, scopes)}
}

func storageDir(t *testing.T, st *model.Storage) string {
	t.Helper()
	var cfg struct {
		Path string `json:"path"`
	}
	require.NoError(t, json.Unmarshal(st.ConfigJSON, &cfg))
	return cfg.Path
}

func writeOnDisk(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
}

func (c *confinedDav) do(t *testing.T, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	return c.ha.req(t, method, path, c.user, c.token, body, hdr)
}

// raw serves one request straight to the handler, with the path exactly as
// written: the client and the test server's mux would clean a `..` out of it
// first, and chi, which serves /dav in production, does not.
func (c *confinedDav) raw(t *testing.T, method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.SetBasicAuth(c.user, c.token)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	c.ha.h.ServeHTTP(w, r)
	return w
}

func (c *confinedDav) onDisk(t *testing.T, rel string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func TestConfinedTokenIsHonoredAndWalksToItsFolder(t *testing.T) {
	c := newConfinedDav(t, "read,write,delete,root:depo://games/saves")
	depth1 := map[string]string{"Depth": "1"}

	// The root collection: the token's storage, and no other.
	resp := c.do(t, "PROPFIND", "/dav/", "", depth1)
	require.Equal(t, http.StatusMultiStatus, resp.StatusCode)
	body := bodyString(t, resp)
	require.Contains(t, body, "/dav/depo/")
	require.NotContains(t, body, "baska")

	// The folders on the way: nothing but the next step.
	resp = c.do(t, "PROPFIND", "/dav/depo/", "", depth1)
	require.Equal(t, http.StatusMultiStatus, resp.StatusCode)
	body = bodyString(t, resp)
	require.Contains(t, body, "/dav/depo/games/")
	require.NotContains(t, body, "secret.txt")

	resp = c.do(t, "PROPFIND", "/dav/depo/games/", "", depth1)
	require.Equal(t, http.StatusMultiStatus, resp.StatusCode)
	body = bodyString(t, resp)
	require.Contains(t, body, "/dav/depo/games/saves/")
	require.NotContains(t, body, "other")
	require.NotContains(t, body, "readme.txt")

	// The folder itself: all of it.
	resp = c.do(t, "PROPFIND", "/dav/depo/games/saves/", "", depth1)
	require.Equal(t, http.StatusMultiStatus, resp.StatusCode)
	require.Contains(t, bodyString(t, resp), "slot1.srm")

	resp = c.do(t, http.MethodGet, "/dav/depo/games/saves/slot1.srm", "", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "save-1", bodyString(t, resp))

	resp = c.do(t, http.MethodPut, "/dav/depo/games/saves/slot2.srm", "save-2", nil)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	got, ok := c.onDisk(t, "games/saves/slot2.srm")
	require.True(t, ok)
	require.Equal(t, "save-2", got)

	resp = c.do(t, "MKCOL", "/dav/depo/games/saves/states", "", nil)
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	resp = c.do(t, "COPY", "/dav/depo/games/saves/slot1.srm", "", map[string]string{
		"Destination": c.ha.srv.URL + "/dav/depo/games/saves/states/slot1.srm",
	})
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	resp = c.do(t, "MOVE", "/dav/depo/games/saves/slot2.srm", "", map[string]string{
		"Destination": c.ha.srv.URL + "/dav/depo/games/saves/states/slot2.srm",
	})
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	resp = c.do(t, http.MethodDelete, "/dav/depo/games/saves/states/slot2.srm", "", nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)

	lockBody := `<?xml version="1.0" encoding="utf-8"?>
<D:lockinfo xmlns:D="DAV:">
  <D:lockscope><D:exclusive/></D:lockscope>
  <D:locktype><D:write/></D:locktype>
  <D:owner>retroarch</D:owner>
</D:lockinfo>`
	resp = c.do(t, "LOCK", "/dav/depo/games/saves/slot1.srm", lockBody, map[string]string{"Timeout": "Second-60", "Depth": "0"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = c.do(t, "LOCK", "/dav/depo/secret.txt", lockBody, map[string]string{"Timeout": "Second-60", "Depth": "0"})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// Everything outside the folder answers as an account without access: reads
// 404 (no existence oracle), writes 403, another storage 404.
func TestConfinedTokenReachesNothingOutsideItsFolder(t *testing.T) {
	c := newConfinedDav(t, "read,write,delete,root:depo://games/saves")

	for _, p := range []string{
		"/dav/depo/secret.txt",
		"/dav/depo/games/readme.txt",
		"/dav/depo/games/other/x.txt",
		"/dav/baska/b.txt",
	} {
		resp := c.do(t, http.MethodGet, p, "", nil)
		require.Equal(t, http.StatusNotFound, resp.StatusCode, "GET %s", p)
	}
	for _, p := range []string{"/dav/baska/", "/dav/depo/games/other/"} {
		resp := c.do(t, "PROPFIND", p, "", map[string]string{"Depth": "1"})
		require.Equal(t, http.StatusNotFound, resp.StatusCode, "PROPFIND %s", p)
	}

	for _, p := range []string{"/dav/depo/new.txt", "/dav/depo/games/new.txt", "/dav/depo/games/other/new.txt"} {
		resp := c.do(t, http.MethodPut, p, "x", nil)
		require.Equal(t, http.StatusForbidden, resp.StatusCode, "PUT %s", p)
	}
	resp := c.do(t, http.MethodPut, "/dav/baska/new.txt", "x", nil)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	resp = c.do(t, "MKCOL", "/dav/depo/games/new", "", nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	for _, p := range []string{"/dav/depo/secret.txt", "/dav/depo/games/readme.txt", "/dav/depo/games"} {
		resp := c.do(t, http.MethodDelete, p, "", nil)
		require.Equal(t, http.StatusForbidden, resp.StatusCode, "DELETE %s", p)
	}
	_, ok := c.onDisk(t, "secret.txt")
	require.True(t, ok)
	_, ok = c.onDisk(t, "games/readme.txt")
	require.True(t, ok)
}

// The folder is the token's root: not deleted, moved or replaced, as no door
// deletes a storage's root.
func TestConfinedTokenCannotRemoveOrReplaceItsFolder(t *testing.T) {
	c := newConfinedDav(t, "read,write,delete,root:depo://games/saves")

	resp := c.do(t, http.MethodDelete, "/dav/depo/games/saves", "", nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Contains(t, bodyString(t, resp), "limited to this folder")

	resp = c.do(t, "MOVE", "/dav/depo/games/saves", "", map[string]string{
		"Destination": c.ha.srv.URL + "/dav/depo/games/saves2",
	})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	resp = c.do(t, http.MethodPut, "/dav/depo/games/saves/tmp.srm", "tmp", nil)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp = c.do(t, "MOVE", "/dav/depo/games/saves/tmp.srm", "", map[string]string{
		"Destination": c.ha.srv.URL + "/dav/depo/games/saves",
		"Overwrite":   "T",
	})
	require.Equal(t, http.StatusForbidden, resp.StatusCode)

	got, ok := c.onDisk(t, "games/saves/slot1.srm")
	require.True(t, ok)
	require.Equal(t, "save-1", got)
}

// ⚠ The ways out: `..` written raw, URL-encoded, encoded slashes, a backslash
// a Windows host reads as a separator, and a MOVE or COPY Destination outside
// the folder or on another storage. Each is refused, and nothing outside the
// folder changes.
func TestConfinedTokenCannotEscapeItsFolder(t *testing.T) {
	c := newConfinedDav(t, "read,write,delete,root:depo://games/saves")

	for _, target := range []string{
		"/dav/depo/games/saves/../../secret.txt",
		"/dav/depo/games/saves/%2e%2e/%2e%2e/secret.txt",
		"/dav/depo/games/saves/..%2f..%2fsecret.txt",
		"/dav/depo/games/saves/%2E%2E%2F%2E%2E%2Fsecret.txt",
		"/dav/depo/games/saves/..%5c..%5csecret.txt",
		"/dav/depo/games/saves/../other/x.txt",
	} {
		w := c.raw(t, http.MethodGet, target, "", nil)
		require.Equal(t, http.StatusNotFound, w.Code, "GET %s", target)
		require.NotContains(t, w.Body.String(), "secret")
		require.NotContains(t, w.Body.String(), "other")

		w = c.raw(t, http.MethodPut, target, "pwned", nil)
		require.NotEqual(t, http.StatusCreated, w.Code, "PUT %s", target)
		require.NotEqual(t, http.StatusNoContent, w.Code, "PUT %s", target)

		w = c.raw(t, http.MethodDelete, target, "", nil)
		require.NotEqual(t, http.StatusNoContent, w.Code, "DELETE %s", target)
	}
	got, ok := c.onDisk(t, "secret.txt")
	require.True(t, ok)
	require.Equal(t, "secret", got)
	got, ok = c.onDisk(t, "games/other/x.txt")
	require.True(t, ok)
	require.Equal(t, "other", got)

	// A Destination outside the folder.
	for _, dest := range []string{
		"/dav/depo/stolen.srm",
		"/dav/depo/games/stolen.srm",
		"/dav/depo/games/saves/../../stolen.srm",
		"/dav/depo/games/saves/%2e%2e/%2e%2e/stolen.srm",
	} {
		for _, m := range []string{"COPY", "MOVE"} {
			w := c.raw(t, m, "/dav/depo/games/saves/slot1.srm", "", map[string]string{"Destination": "http://example.com" + dest})
			require.Equal(t, http.StatusForbidden, w.Code, "%s to %s", m, dest)
		}
	}
	// On another storage.
	w := c.raw(t, "COPY", "/dav/depo/games/saves/slot1.srm", "", map[string]string{"Destination": "http://example.com/dav/baska/stolen.srm"})
	require.Equal(t, http.StatusConflict, w.Code)
	// From outside into the folder: refused at the source, as for an account
	// without access there (the answer is the same whether it exists or not).
	w = c.raw(t, "COPY", "/dav/depo/secret.txt", "", map[string]string{"Destination": "http://example.com/dav/depo/games/saves/secret.txt"})
	require.Equal(t, http.StatusForbidden, w.Code)
	w = c.raw(t, "COPY", "/dav/depo/no-such.txt", "", map[string]string{"Destination": "http://example.com/dav/depo/games/saves/no-such.txt"})
	require.Equal(t, http.StatusForbidden, w.Code)

	for _, rel := range []string{"stolen.srm", "games/stolen.srm", "games/saves/secret.txt"} {
		_, ok := c.onDisk(t, rel)
		require.False(t, ok, "%s was written", rel)
	}
	_, ok = c.onDisk(t, "games/saves/slot1.srm")
	require.True(t, ok)
	_, err := os.Stat(filepath.Join(storageDir(t, mustStorage(t, c.ha, "baska")), "stolen.srm"))
	require.True(t, os.IsNotExist(err))
}

// A symlink in the folder that leads out of the storage serves nothing: the
// local driver refuses a link whose target leaves its root (follow_symlinks
// off, the default), whatever the token.
func TestConfinedTokenSymlinkOutOfTheStorageServesNothing(t *testing.T) {
	c := newConfinedDav(t, "read,write,delete,root:depo://games/saves")
	outside := t.TempDir()
	writeOnDisk(t, outside, "host.txt", "host file")
	if err := os.Symlink(outside, filepath.Join(c.root, "games", "saves", "link")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	resp := c.do(t, http.MethodGet, "/dav/depo/games/saves/link/host.txt", "", nil)
	require.NotEqual(t, http.StatusOK, resp.StatusCode)
	require.NotContains(t, bodyString(t, resp), "host file")
}

// A token limited to a folder of an RBAC-on storage reaches no more than its
// account's grants there: the confinement narrows the grants, never widens
// them.
func TestConfinedTokenNeverWidensTheAccountsGrants(t *testing.T) {
	ha := newHarness(t)
	st := ha.addStorage(t, "depo", false, true)
	root := storageDir(t, st)
	writeOnDisk(t, root, "games/saves/slot1.srm", "save-1")
	writeOnDisk(t, root, "games/saves/private/p.srm", "private")
	dbtest.SeedRegularUser(t, ha.store, "retroarch@test.local", "RetroPass!1")
	u, err := ha.store.GetUserByEmail(context.Background(), "retroarch@test.local")
	require.NoError(t, err)
	_, err = ha.store.CreateFileGrant(context.Background(), &model.FileGrant{
		StorageID: st.ID, PathPrefix: "games/saves/private", IsDir: true, UserID: u.ID, Level: "viewer",
	})
	require.NoError(t, err)
	tok := ha.mintToken(t, u.ID, "read,write,root:depo://games/saves")

	resp := ha.req(t, http.MethodGet, "/dav/depo/games/saves/slot1.srm", "retroarch@test.local", tok, "", nil)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	resp = ha.req(t, http.MethodGet, "/dav/depo/games/saves/private/p.srm", "retroarch@test.local", tok, "", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = ha.req(t, http.MethodPut, "/dav/depo/games/saves/private/new.srm", "retroarch@test.local", tok, "x", nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func mustStorage(t *testing.T, ha *harness, name string) *model.Storage {
	t.Helper()
	st, err := ha.store.GetStorageByName(context.Background(), name)
	require.NoError(t, err)
	require.NotNil(t, st)
	return st
}
