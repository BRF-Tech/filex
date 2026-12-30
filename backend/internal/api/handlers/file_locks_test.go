package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Who is editing a file, over the API (handlers/file_locks.go).

const (
	lockVerbs   = "read,write,delete"
	davLockInfo = `<?xml version="1.0"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>x</D:owner></D:lockinfo>`
)

type lockFix struct {
	srv   *httptest.Server
	store db.Store
	st    *model.Storage
	root  string
	admin string
	// ada and bora may edit, veli may look; each by their id and a token.
	ada, bora, veli       string
	adaID, boraID, veliID int64
}

func newLockFix(t *testing.T, cfg func(*config.Config)) *lockFix {
	t.Helper()
	ctx := context.Background()
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) {
		c.DAV.Enabled = true
		if cfg != nil {
			cfg(c)
		}
	}, func(d *api.Deps) { d.StorageResolver = verbLocalResolver(d.Store) })
	f := &lockFix{srv: srv, store: store, root: t.TempDir()}
	f.st = f.storage(t, "depo", f.root, false)
	adminID, _ := testutil.SeedAdminUser(t, store)
	f.admin = testutil.NewAPIToken(t, store, adminID, lockVerbs)
	person := func(name, role string) (int64, string) {
		u, err := store.CreateUser(ctx, strings.ToLower(name)+"@test.local", "x", role, "en", "UTC")
		require.NoError(t, err)
		require.NoError(t, store.UpdateUserDisplayName(ctx, u.ID, name))
		return u.ID, testutil.NewAPIToken(t, store, u.ID, lockVerbs)
	}
	f.adaID, f.ada = person("Ada", model.RoleUser)
	f.boraID, f.bora = person("Bora", model.RoleUser)
	f.veliID, f.veli = person("Veli", model.RoleViewer)
	return f
}

func (f *lockFix) storage(t *testing.T, name, root string, rbac bool) *model.Storage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"root": root})
	require.NoError(t, err)
	st, err := f.store.CreateStorage(context.Background(), &model.Storage{
		Name: name, Driver: "local", MountPath: "/" + name, ConfigJSON: raw,
		SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true, RBACEnabled: rbac,
	})
	require.NoError(t, err)
	return st
}

func (f *lockFix) file(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
}

func lockCall(t *testing.T, base, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rdr)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Filex-Token", token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		m = map[string]any{"_raw": string(raw)}
	}
	return resp.StatusCode, m
}

func (f *lockFix) call(t *testing.T, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	return lockCall(t, f.srv.URL, token, method, path, body)
}

func (f *lockFix) take(t *testing.T, token, path, label string) (int, map[string]any) {
	t.Helper()
	return f.call(t, token, http.MethodPost, "/api/files/locks", map[string]any{"path": path, "client": "mount", "label": label})
}

func (f *lockFix) tokens(t *testing.T, who, verb string, tokens ...any) (int, []any) {
	t.Helper()
	code, m := f.call(t, who, http.MethodPost, "/api/files/locks/"+verb, map[string]any{"tokens": tokens})
	locks, _ := m["locks"].([]any)
	return code, locks
}

func (f *lockFix) who(t *testing.T, token, path string) (int, map[string]any) {
	t.Helper()
	return f.call(t, token, http.MethodGet, "/api/files/locks?path="+url.QueryEscape(path), nil)
}

func TestFileLockTakeRenewRelease(t *testing.T) {
	f := newLockFix(t, nil)
	const doc = "depo://Rapor/yıl sonu.docx"
	f.file(t, f.root, "Rapor/yıl sonu.docx")

	code, got := f.take(t, f.ada, doc, "ADA-LAPTOP")
	require.Equal(t, http.StatusOK, code, "%v", got)
	require.Equal(t, float64(180), got["lease_seconds"])
	require.Equal(t, float64(60), got["renew_seconds"])
	require.Equal(t, float64(30), got["release_seconds"])
	token := got["token"]
	require.NotEmpty(t, token)

	// The next one is told who, and not what computer they sit at.
	code, no := f.take(t, f.bora, doc, "BORA-PC")
	require.Equal(t, http.StatusLocked, code)
	require.Equal(t, "file_locked", no["error"])
	require.Contains(t, no["message"], "Ada is editing this file")
	holder := no["holder"].(map[string]any)
	require.Equal(t, "Ada", holder["name"])
	require.Equal(t, false, holder["mine"])
	require.NotContains(t, fmt.Sprint(no), "ADA-LAPTOP")

	// The same person at another computer is stopped too, and told where.
	code, no = f.take(t, f.ada, doc, "ADA-HOME")
	require.Equal(t, http.StatusLocked, code)
	require.Contains(t, no["message"], "ADA-LAPTOP")
	require.Equal(t, true, no["holder"].(map[string]any)["mine"])

	// Asked about the file, what is in a folder is not looked for.
	_, seen := f.who(t, f.ada, doc)
	require.Empty(t, seen["inside"])
	require.Contains(t, seen["lock"].(map[string]any), "device")
	_, seen = f.who(t, f.bora, "depo://Rapor")
	require.Len(t, seen["inside"], 1)
	require.NotContains(t, fmt.Sprint(seen), "device")

	// Renewed by its holder, and by nobody else with the token.
	code, locks := f.tokens(t, f.ada, "renew", token)
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, locks[0].(map[string]any)["expires_at"])
	_, locks = f.tokens(t, f.bora, "renew", token)
	require.Equal(t, filelock.ReasonExpired, locks[0].(map[string]any)["lost"])
	code, _ = f.tokens(t, f.bora, "release", token)
	require.Equal(t, http.StatusNoContent, code)
	code, _ = f.take(t, f.bora, doc, "")
	require.Equal(t, http.StatusLocked, code, "somebody else let go of the lock")

	code, _ = f.tokens(t, f.ada, "release", token, "opaquelocktoken:nothing")
	require.Equal(t, http.StatusNoContent, code)
	code, _ = f.take(t, f.bora, doc, "")
	require.Equal(t, http.StatusOK, code)
	_, locks = f.tokens(t, f.ada, "renew", token)
	require.Equal(t, filelock.ReasonExpired, locks[0].(map[string]any)["lost"])
}

// A lock taken over the API and one a WebDAV client takes are one lock, by
// whichever name the storage is called.
func TestFileLockAndWebDAVStopEachOther(t *testing.T) {
	f := newLockFix(t, nil)
	f.file(t, f.root, "a.docx")
	f.file(t, f.root, "d/b.docx")
	dav := func(token, email, method, path, body string, hdr ...string) *http.Response {
		req, err := http.NewRequest(method, f.srv.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.SetBasicAuth(email, token)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}

	code, got := f.take(t, f.ada, "depo://a.docx", "")
	require.Equal(t, http.StatusOK, code)
	for _, path := range []string{"/dav/depo/a.docx", "/dav/" + f.st.UID + "/a.docx"} {
		require.Equal(t, http.StatusLocked, dav(f.bora, "bora@test.local", http.MethodPut, path, "bora's").StatusCode, path)
		require.Equal(t, http.StatusLocked, dav(f.bora, "bora@test.local", "LOCK", path, davLockInfo).StatusCode, path)
	}
	code, _ = f.tokens(t, f.ada, "release", got["token"])
	require.Equal(t, http.StatusNoContent, code)

	resp := dav(f.bora, "bora@test.local", "LOCK", "/dav/"+f.st.UID+"/a.docx", davLockInfo)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	code, no := f.take(t, f.ada, "depo://a.docx", "")
	require.Equal(t, http.StatusLocked, code)
	require.Equal(t, "Bora", no["holder"].(map[string]any)["name"])
	ifHdr := "(" + resp.Header.Get("Lock-Token") + ")"
	require.Equal(t, http.StatusCreated, dav(f.bora, "bora@test.local", http.MethodPut, "/dav/depo/a.docx", "bora's", "If", ifHdr).StatusCode)

	// A folder with somebody else's lock in it stays; its owner's and an
	// administrator's way out is to end the lock.
	code, got = f.take(t, f.ada, "depo://d/b.docx", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, http.StatusLocked, dav(f.bora, "bora@test.local", http.MethodDelete, "/dav/depo/d", "").StatusCode)
	code, _ = f.call(t, f.bora, http.MethodPost, "/api/files/locks/break", map[string]any{"path": "depo://d"})
	require.Equal(t, http.StatusForbidden, code)
	code, m := f.call(t, f.admin, http.MethodPost, "/api/files/locks/break", map[string]any{"path": "depo://d"})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, float64(1), m["broken"])
	require.Equal(t, http.StatusNoContent, dav(f.bora, "bora@test.local", http.MethodDelete, "/dav/depo/d", "").StatusCode)
	_, locks := f.tokens(t, f.ada, "renew", got["token"])
	lost := locks[0].(map[string]any)
	require.Equal(t, filelock.ReasonBroken, lost["lost"])
	require.NotEmpty(t, lost["by"])
}

// The web page, the API's own writes and SFTP are not stopped: a lock warns.
func TestAFileLockDoesNotStopTheWebPage(t *testing.T) {
	f := newLockFix(t, nil)
	f.file(t, f.root, "a.txt")
	code, _ := f.take(t, f.ada, "depo://a.txt", "")
	require.Equal(t, http.StatusOK, code)
	code, m := f.call(t, f.bora, http.MethodPost, "/api/files/manager?q=rename&adapter=depo&path="+url.QueryEscape("depo://"),
		map[string]any{"item": "depo://a.txt", "name": "b.txt"})
	require.Equal(t, http.StatusOK, code, "%v", m)
}

func TestWhoMayTakeAFileLock(t *testing.T) {
	f := newLockFix(t, nil)
	f.file(t, f.root, "a.docx")
	refused := func(want int, token, path string) {
		t.Helper()
		code, m := f.take(t, token, path, "")
		require.Equal(t, want, code, "%s: %v", path, m)
	}
	refused(http.StatusForbidden, f.veli, "depo://a.docx")
	refused(http.StatusForbidden, testutil.NewAPIToken(t, f.store, f.adaID, "read"), "depo://a.docx")
	refused(http.StatusUnauthorized, "filex_nobody", "depo://a.docx")
	refused(http.StatusBadRequest, f.ada, "yok://a.docx")
	refused(http.StatusBadRequest, f.ada, "depo://")
	refused(http.StatusBadRequest, f.ada, "depo://x/../../a.docx")
	refused(http.StatusForbidden, f.ada, "depo://.filex-trash/a.docx")
	require.NoError(t, os.Mkdir(filepath.Join(f.root, "klasör"), 0o755))
	refused(http.StatusBadRequest, f.ada, "depo://klasör")
	code, _ := f.call(t, f.ada, http.MethodPost, "/api/files/locks", map[string]any{"path": "depo://a.docx", "client": "webdav"})
	require.Equal(t, http.StatusBadRequest, code)
	// A file that is not there yet: whoever may make it.
	code, _ = f.take(t, f.ada, "depo://yeni.docx", "")
	require.Equal(t, http.StatusOK, code)
	refused(http.StatusForbidden, f.veli, "depo://baska.docx")

	// Whoever may read the file may know who has it open.
	code, m := f.who(t, f.veli, "depo://yeni.docx")
	require.Equal(t, http.StatusOK, code)
	lock := m["lock"].(map[string]any)
	require.Equal(t, "Ada", lock["name"])
	require.Equal(t, false, lock["may_break"])
	require.NotContains(t, lock, "label")
}

// On a storage with grants: who has a document open is said to those who may
// open it, in the listing as in the answer, and to nobody else.
func TestAFileLockIsNobodysBusinessWithoutAccess(t *testing.T) {
	f := newLockFix(t, nil)
	ctx := context.Background()
	root := t.TempDir()
	st := f.storage(t, "gizli", root, true)
	f.file(t, root, "maaş/liste.xlsx")
	f.file(t, root, "maaş/ortak/not.docx")
	grant := func(uid int64, prefix, level string, dir bool) {
		_, err := f.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, UserID: uid, PathPrefix: prefix, IsDir: dir, Level: level})
		require.NoError(t, err)
	}
	grant(f.adaID, "maaş", model.GrantEditor, true)
	grant(f.boraID, "maaş/ortak", model.GrantEditor, true)
	grant(f.veliID, "maaş", model.GrantViewer, true)

	code, _ := f.take(t, f.ada, "gizli://maaş/liste.xlsx", "")
	require.Equal(t, http.StatusOK, code)
	code, _ = f.take(t, f.ada, "gizli://maaş/ortak/not.docx", "")
	require.Equal(t, http.StatusOK, code)

	// Bora passes through maaş on the way to ortak, and may not open liste.
	for _, p := range []string{"gizli://maaş/liste.xlsx", "gizli://maaş/yok.xlsx"} {
		code, m := f.who(t, f.bora, p)
		require.Equal(t, http.StatusNotFound, code, p)
		require.NotContains(t, fmt.Sprint(m), "Ada")
		code, m = f.take(t, f.bora, p, "")
		require.Equal(t, http.StatusNotFound, code, p)
		require.NotContains(t, fmt.Sprint(m), "Ada")
		code, m = f.call(t, f.bora, http.MethodPost, "/api/files/locks/break", map[string]any{"path": p})
		require.Equal(t, http.StatusNotFound, code, p)
		require.NotContains(t, fmt.Sprint(m), "Ada")
	}
	// On the folder Bora is told of the one lock they may read, not of two.
	code, m := f.call(t, f.bora, http.MethodPost, "/api/files/locks/break", map[string]any{"path": "gizli://maaş"})
	require.Equal(t, http.StatusForbidden, code, "%v", m)
	inside := func(token, path string) (paths []string) {
		code, m := f.who(t, token, path)
		require.Equal(t, http.StatusOK, code)
		for _, l := range m["inside"].([]any) {
			paths = append(paths, l.(map[string]any)["path"].(string))
		}
		return paths
	}
	require.Equal(t, []string{"gizli://maaş/ortak/not.docx"}, inside(f.bora, "gizli://maaş"))
	require.ElementsMatch(t, []string{"gizli://maaş/liste.xlsx", "gizli://maaş/ortak/not.docx"}, inside(f.veli, "gizli://maaş"))

	editing := func(token, dir, name string) (map[string]any, bool) {
		code, m := f.call(t, token, http.MethodGet, "/api/files/manager?q=index&adapter=gizli&path="+url.QueryEscape("gizli://"+dir), nil)
		require.Equal(t, http.StatusOK, code, "%v", m)
		for _, e := range m["files"].([]any) {
			row := e.(map[string]any)
			if row["basename"] == name {
				v, _ := row["editing"].(map[string]any)
				return v, true
			}
		}
		return nil, false
	}
	mark, there := editing(f.veli, "maaş", "liste.xlsx")
	require.True(t, there)
	require.Equal(t, "Ada", mark["name"])
	require.Equal(t, false, mark["mine"])
	mark, _ = editing(f.ada, "maaş", "liste.xlsx")
	require.Equal(t, true, mark["mine"])
	_, there = editing(f.bora, "maaş", "liste.xlsx")
	require.False(t, there)

	// Access taken away: the lock is lost with the next renewal, and says
	// nothing of who has the file now.
	code, got := f.take(t, f.bora, "gizli://maaş/ortak/iki.docx", "")
	require.Equal(t, http.StatusOK, code)
	grants, err := f.store.ListFileGrantsByStorage(ctx, st.ID)
	require.NoError(t, err)
	for _, g := range grants {
		if g.UserID == f.boraID {
			require.NoError(t, f.store.DeleteFileGrant(ctx, g.ID))
		}
	}
	require.Eventually(t, func() bool {
		_, locks := f.tokens(t, f.bora, "renew", got["token"])
		return locks[0].(map[string]any)["lost"] == filelock.ReasonDenied
	}, 20*time.Second, 200*time.Millisecond, "a lock outlived the right to change the file")
	code, _ = f.take(t, f.ada, "gizli://maaş/ortak/iki.docx", "")
	require.Equal(t, http.StatusOK, code)
}

// Another tenant's storage is not there: not for a lock, not for the question
// who has one, and not for ending one.
func TestFileLocksStayInTheirTenant(t *testing.T) {
	ctx := context.Background()
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) { c.MultiTenant = true },
		func(d *api.Deps) { d.StorageResolver = verbLocalResolver(d.Store) })
	type side struct{ admin, member string }
	tenant := func(slug string) side {
		id, email, _ := seedTenant(t, store, slug, "admin@"+slug+".test", false)
		admin, err := store.GetUserByEmail(ctx, email)
		require.NoError(t, err)
		member := seedUserIn(t, store, id, "uye@"+slug+".test")
		raw, err := json.Marshal(map[string]any{"root": t.TempDir()})
		require.NoError(t, err)
		st, err := store.CreateStorage(ctx, &model.Storage{Name: slug + "-depo", Driver: "local", MountPath: "/" + slug, ConfigJSON: raw,
			SyncMode: model.SyncModePoll, SyncIntervalS: 900, Enabled: true})
		require.NoError(t, err)
		require.NoError(t, store.LinkProviderStorage(ctx, id, st.ID))
		return side{testutil.NewAPIToken(t, store, admin.ID, lockVerbs), testutil.NewAPIToken(t, store, member, lockVerbs)}
	}
	a, b := tenant("acme"), tenant("globex")
	call := func(token, method, path string, body any) (int, map[string]any) {
		return lockCall(t, srv.URL, token, method, path, body)
	}
	take := func(token, path string) (int, map[string]any) {
		return call(token, http.MethodPost, "/api/files/locks", map[string]any{"path": path, "client": "mount"})
	}
	code, got := take(a.member, "acme-depo://a.docx")
	require.Equal(t, http.StatusOK, code, "%v", got)

	for _, who := range []string{b.member, b.admin} {
		for _, storage := range []string{"acme-depo", "yok-depo"} {
			p := storage + "://a.docx"
			c1, m1 := take(who, p)
			c2, m2 := call(who, http.MethodGet, "/api/files/locks?path="+url.QueryEscape(p), nil)
			c3, m3 := call(who, http.MethodPost, "/api/files/locks/break", map[string]any{"path": p})
			for _, c := range []int{c1, c2, c3} {
				require.Equal(t, http.StatusBadRequest, c, p)
			}
			for _, m := range []map[string]any{m1, m2, m3} {
				require.Equal(t, map[string]any{"error": "unknown adapter: " + storage}, m)
			}
		}
		_, m := call(who, http.MethodPost, "/api/files/locks/renew", map[string]any{"tokens": []any{got["token"]}})
		require.Equal(t, filelock.ReasonExpired, m["locks"].([]any)[0].(map[string]any)["lost"])
	}
	_, m := call(a.member, http.MethodPost, "/api/files/locks/renew", map[string]any{"tokens": []any{got["token"]}})
	require.Contains(t, m["locks"].([]any)[0], "expires_at", "another tenant ended the lock")
	code, m = call(a.admin, http.MethodPost, "/api/files/locks/break", map[string]any{"path": "acme-depo://a.docx"})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, float64(1), m["broken"])
}

// A token held to a folder locks in that folder and sees no other.
func TestAConfinedTokensFileLocks(t *testing.T) {
	f := newLockFix(t, nil)
	f.file(t, f.root, "kutu/a.docx")
	f.file(t, f.root, "dış.docx")
	kutu := testutil.NewAPIToken(t, f.store, f.boraID, lockVerbs+",root:depo://kutu")
	code, _ := f.take(t, f.ada, "depo://dış.docx", "")
	require.Equal(t, http.StatusOK, code)
	code, m := f.who(t, kutu, "depo://dış.docx")
	require.NotEqual(t, http.StatusOK, code)
	require.NotContains(t, fmt.Sprint(m), "Ada")
	code, m = f.take(t, kutu, "depo://dış.docx", "")
	require.NotEqual(t, http.StatusOK, code)
	require.NotContains(t, fmt.Sprint(m), "Ada")
	code, m = f.take(t, kutu, "depo://kutu/a.docx", "")
	require.Equal(t, http.StatusOK, code, "%v", m)
}

// Who may end a lock: its holder, the file's owner, an administrator - and it
// is written down who did.
func TestWhoMayBreakAFileLock(t *testing.T) {
	f := newLockFix(t, nil)
	ctx := context.Background()
	n := seedNodeIn(t, f.store, f.st.ID, "/a.docx")
	f.file(t, f.root, "a.docx")
	require.NoError(t, f.store.SetNodeOwner(ctx, n.ID, &f.boraID))
	brk := func(token string) (int, map[string]any) {
		return f.call(t, token, http.MethodPost, "/api/files/locks/break", map[string]any{"path": "depo://a.docx"})
	}
	code, _ := f.take(t, f.ada, "depo://a.docx", "ADA-LAPTOP")
	require.Equal(t, http.StatusOK, code)
	code, _ = brk(f.veli)
	require.Equal(t, http.StatusForbidden, code)
	for _, token := range []string{f.ada, f.bora, f.admin} {
		code, m := brk(token)
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, float64(1), m["broken"])
		code, m = brk(token)
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, float64(0), m["broken"], "nothing is left to end")
		code, _ = f.take(t, f.ada, "depo://a.docx", "ADA-LAPTOP")
		require.Equal(t, http.StatusOK, code)
	}
	entries, err := f.store.ListAuditRecent(ctx, 50)
	require.NoError(t, err)
	broken := 0
	for _, e := range entries {
		if e.Action == "file.lock_break" {
			broken++
			require.Equal(t, "depo://a.docx", e.TargetID)
		}
	}
	require.Equal(t, 3, broken)
}

func TestFileLocksSwitchedOffAndBounded(t *testing.T) {
	f := newLockFix(t, func(c *config.Config) { c.FileLocks = false })
	for _, r := range [][2]string{{http.MethodPost, "/api/files/locks"}, {http.MethodPost, "/api/files/locks/renew"}, {http.MethodPost, "/api/files/locks/release"},
		{http.MethodPost, "/api/files/locks/break"}, {http.MethodGet, "/api/files/locks?path=depo://a.docx"}} {
		code, m := f.call(t, f.ada, r[0], r[1], map[string]any{"path": "depo://a.docx", "client": "mount"})
		require.Equal(t, http.StatusNotImplemented, code, r[1])
		require.Equal(t, "file_locks_off", m["error"])
	}

	f = newLockFix(t, func(c *config.Config) { c.FileLocksPerUser = 2 })
	for i, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		code, m := f.take(t, f.ada, fmt.Sprintf("depo://%d.docx", i), "")
		require.Equal(t, want, code, "%v", m)
	}
	code, _ := f.take(t, f.bora, "depo://2.docx", "")
	require.Equal(t, http.StatusOK, code)
}

// The lock table cannot be read: 503, which a drive reads as "no lock to be
// had" and opens the file, and a listing without its marks. Over WebDAV a LOCK
// is 503 as well, and a save that presents no lock goes on.
func TestFileLocksWhenTheTableCannotBeRead(t *testing.T) {
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) { c.DAV.Enabled = true }, func(d *api.Deps) {
		d.StorageResolver = verbLocalResolver(d.Store)
		d.Store = noLockTable{d.Store}
	})
	f := &lockFix{srv: srv, store: store, root: t.TempDir()}
	f.st = f.storage(t, "depo", f.root, false)
	f.file(t, f.root, "a.docx")
	adminID, adminEmail := testutil.SeedAdminUser(t, store)
	f.admin = testutil.NewAPIToken(t, store, adminID, lockVerbs)

	code, m := f.take(t, f.admin, "depo://a.docx", "")
	require.Equal(t, http.StatusServiceUnavailable, code)
	require.Equal(t, "file_locks_unavailable", m["error"])
	code, _ = f.tokens(t, f.admin, "renew", "opaquelocktoken:x")
	require.Equal(t, http.StatusServiceUnavailable, code)
	code, m = f.call(t, f.admin, http.MethodGet, "/api/files/manager?q=index&adapter=depo&path="+url.QueryEscape("depo://"), nil)
	require.Equal(t, http.StatusOK, code)
	require.Len(t, m["files"], 1)

	dav := func(method, body string, hdr map[string]string) int {
		req, err := http.NewRequest(method, srv.URL+"/dav/depo/a.docx", strings.NewReader(body))
		require.NoError(t, err)
		req.SetBasicAuth(adminEmail, f.admin) // a token signs in only under its own account's name
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, http.StatusCreated, dav(http.MethodPut, "saved", nil), "a save was lost to the lock table")
	got, err := os.ReadFile(filepath.Join(f.root, "a.docx"))
	require.NoError(t, err)
	require.Equal(t, "saved", string(got))
	require.Equal(t, http.StatusServiceUnavailable, dav("LOCK", davLockInfo, nil))
	require.Equal(t, http.StatusServiceUnavailable, dav("LOCK", "", map[string]string{"If": "(<opaquelocktoken:x>)"}), "a refresh")
	require.Equal(t, http.StatusServiceUnavailable, dav("UNLOCK", "", map[string]string{"Lock-Token": "<opaquelocktoken:x>"}))
	require.Equal(t, http.StatusServiceUnavailable, dav(http.MethodPut, "x", map[string]string{"If": "(<opaquelocktoken:x>)"}))
	require.Equal(t, http.StatusServiceUnavailable, dav(http.MethodDelete, "", nil))
}

// An explorer that shows the folder hears of a lock taken and let go of, and
// the frame does not say whose or on what.
func TestAFileLockIsAnnouncedToTheFolder(t *testing.T) {
	f := newLockFix(t, nil)
	f.file(t, f.root, "d/a.docx")
	conn := openSocket(t, f.srv.URL, nil, http.Header{"X-Filex-Token": {f.veli}}, "")
	frames := map[string]chan string{"change": make(chan string, 16), "presence": make(chan string, 16)}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var m struct{ Type string }
			if json.Unmarshal(data, &m) == nil && frames[m.Type] != nil {
				frames[m.Type] <- string(data)
			}
		}
	}()
	next := func(kind, when string) string {
		t.Helper()
		select {
		case m := <-frames[kind]:
			return m
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s frame: %s", kind, when)
			return ""
		}
	}
	require.NoError(t, conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"subscribe","path":"depo://d"}`)))
	next("presence", "subscribed")
	code, got := f.take(t, f.ada, "depo://d/a.docx", "ADA-LAPTOP")
	require.Equal(t, http.StatusOK, code)
	frame := next("change", "taken")
	for _, no := range []string{"Ada", "ADA-LAPTOP", "a.docx"} {
		require.NotContains(t, frame, no)
	}
	code, _ = f.tokens(t, f.ada, "release", got["token"])
	require.Equal(t, http.StatusNoContent, code)
	next("change", "let go of")
}

type noLockTable struct{ db.Store }

var errNoLockTable = fmt.Errorf("the lock table does not answer")

func (noLockTable) TakeFileLock(context.Context, *model.FileLock, int64, []string, int) (*model.FileLock, error) {
	return nil, errNoLockTable
}
func (noLockTable) FileLocksAt(context.Context, int64, []string, int64) ([]*model.FileLock, error) {
	return nil, errNoLockTable
}
func (noLockTable) FileLocksIn(context.Context, int64, int64) ([]*model.FileLock, error) {
	return nil, errNoLockTable
}
func (noLockTable) FileLocksByTokens(context.Context, []string) ([]*model.FileLock, error) {
	return nil, errNoLockTable
}
