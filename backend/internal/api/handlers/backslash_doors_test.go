package handlers_test

// A storage behind filex may read a backslash as a separator, whatever host
// filex is on. No door leaves a shared or granted folder through one, and a
// name that holds one stays a name.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

func TestBackslash_NoDoorLeavesItsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the disk under the test server has to be one where a backslash is a name's")
	}
	f := newAppFixture(t, nil)
	id := f.installPlayerApp(t)
	status, raw := f.shareLinks(t, id, true)
	require.Equal(t, http.StatusOK, status, raw)
	ctx := context.Background()
	testutil.SeedRegularUser(t, f.store, "eve@example.com", "eve-password-1")
	eve, err := f.store.GetUserByEmail(ctx, "eve@example.com")
	require.NoError(t, err)
	member := freshClient(t)
	testutil.LoginAs(t, f.srv, member, "eve@example.com", "eve-password-1")
	token := testutil.NewAPIToken(t, f.store, eve.ID, "read,write,delete")

	for _, driver := range []string{"sftp", "ftp", "webdav"} {
		t.Run(driver, func(t *testing.T) {
			disk := t.TempDir()
			put := func(rel, content string) {
				p := filepath.Join(disk, filepath.FromSlash(rel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
			}
			put("store/alice/own.mp4", "OWN")
			put("store/alice/.versions/old.mp4", "OLDER")
			put("store/bob/secret.mp4", "SECRET")
			put("outside.mp4", "OUTSIDE")
			drv, err := storage.Get(driver)
			require.NoError(t, err)
			require.NoError(t, drv.Init(ctx, winserver.Start(t, driver, disk, "store")))
			st, err := f.store.CreateStorage(ctx, &model.Storage{
				Name: driver, Driver: driver, MountPath: "/" + driver, Enabled: true, RBACEnabled: true, ConfigJSON: json.RawMessage(`{}`),
			})
			require.NoError(t, err)
			f.extra[st.ID] = drv
			node, err := f.store.CreateNode(ctx, &model.Node{
				StorageID: st.ID, Name: "alice", Path: "/alice", PathHash: pathkey.Hash(st.ID, "/alice"),
				Type: model.NodeTypeDirectory, SeenAt: time.Now(),
			})
			require.NoError(t, err)
			_, err = f.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: "alice", IsDir: true, UserID: eve.ID, Level: model.GrantEditor})
			require.NoError(t, err)
			link := f.link(t, node, share.CreateOpts{})
			visitor := freshClient(t)

			get := func(c *http.Client, u string) (int, string) {
				req, _ := http.NewRequest(http.MethodGet, f.srv.URL+u, nil)
				switch {
				case strings.HasPrefix(u, "/api/ai/"):
					req.Header.Set("Authorization", "Bearer "+token)
				case strings.HasPrefix(u, "/dav/"):
					req.SetBasicAuth("eve@example.com", token)
				}
				res, err := c.Do(req)
				require.NoError(t, err)
				defer res.Body.Close()
				b := new(strings.Builder)
				_, _ = io.Copy(b, res.Body)
				return res.StatusCode, b.String()
			}
			q := url.QueryEscape
			reads := map[string]struct {
				c *http.Client
				u func(rel string) string
			}{
				"link file":       {visitor, func(r string) string { return "/s/" + link.Token + "/f/" + url.PathEscape(r) }},
				"link app read":   {visitor, func(r string) string { return "/api/public/s/" + link.Token + "/app/player/player/read?path=" + q(r) }},
				"member download": {member, func(r string) string { return "/api/files/manager?action=download&path=" + q(driver+"://alice/"+r) }},
				"member preview":  {member, func(r string) string { return "/api/files/manager?action=preview&path=" + q(driver+"://alice/"+r) }},
				"member api":      {http.DefaultClient, func(r string) string { return "/api/ai/download?path=" + q(driver+"://alice/"+r) }},
			}
			reads["member WebDAV"] = struct {
				c *http.Client
				u func(rel string) string
			}{http.DefaultClient, func(r string) string { return "/dav/" + driver + "/alice/" + url.PathEscape(r) }}
			for name, d := range reads {
				code, body := get(d.c, d.u("own.mp4"))
				require.Equal(t, http.StatusOK, code, "%s, its own file: %s", name, body)
				require.Equal(t, "OWN", body, name)
				for _, rel := range []string{`..\bob\secret.mp4`, `..\..\outside.mp4`, `x\..\..\bob\secret.mp4`} {
					code, body = get(d.c, d.u(rel))
					assert.GreaterOrEqual(t, code, 400, "%s %s", name, rel)
					assert.NotContains(t, body, "SECRET", "%s %s", name, rel)
					assert.NotContains(t, body, "OUTSIDE", "%s %s", name, rel)
				}
			}
			for _, d := range []string{"link file", "link app read"} {
				_, body := get(visitor, reads[d].u(`.versions\old.mp4`))
				assert.NotContains(t, body, "OLDER", d)
			}
			lists := map[string]struct {
				c *http.Client
				u func(rel string) string
			}{
				"link entries": {visitor, func(r string) string { return "/api/public/s/" + link.Token + "/entries?path=" + q(r) }},
				"link page":    {visitor, func(r string) string { return "/s/" + link.Token + "?dir=" + q(r) }},
				"member list":  {member, func(r string) string { return "/api/files/manager?action=index&path=" + q(driver+"://alice/"+r) }},
			}
			for name, d := range lists {
				_, body := get(d.c, d.u(""))
				require.Contains(t, body, "own.mp4", "%s, its own folder", name)
				for _, rel := range []string{`..\bob`, `..\..`} {
					_, body = get(d.c, d.u(rel))
					assert.NotContains(t, body, "secret.mp4", "%s %s", name, rel)
					assert.NotContains(t, body, "outside.mp4", "%s %s", name, rel)
				}
			}

			post := func(u string, body any) {
				b, _ := json.Marshal(body)
				req, _ := http.NewRequest(http.MethodPost, f.srv.URL+u, strings.NewReader(string(b)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+token)
				res, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				_ = res.Body.Close()
				assert.GreaterOrEqual(t, res.StatusCode, 400, "%s %s", u, b)
			}
			out := driver + `://alice/..\bob\`
			post("/api/ai/upload", map[string]any{"path": out + "new.mp4", "content": "EVE"})
			post("/api/ai/move", map[string]any{"src": out + "secret.mp4", "dst": driver + "://alice/taken.mp4"})
			post("/api/ai/move", map[string]any{"src": driver + "://alice/own.mp4", "dst": out + "placed.mp4"})
			post("/api/ai/copy", map[string]any{"src": out + "secret.mp4", "dst": driver + "://alice/taken.mp4"})
			post("/api/ai/delete", map[string]any{"path": out + "secret.mp4"})
			dav := func(method, rel, dest string) {
				req, _ := http.NewRequest(method, f.srv.URL+"/dav/"+driver+"/alice/"+url.PathEscape(rel), strings.NewReader("EVE"))
				req.SetBasicAuth("eve@example.com", token)
				if dest != "" {
					req.Header.Set("Destination", f.srv.URL+"/dav/"+driver+"/alice/"+url.PathEscape(dest))
				}
				res, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				_ = res.Body.Close()
				assert.GreaterOrEqual(t, res.StatusCode, 400, "WebDAV %s %s %s", method, rel, dest)
			}
			dav(http.MethodPut, `..\bob\new.mp4`, "")
			dav(http.MethodPut, `..\bob\secret.mp4`, "")
			dav("MKCOL", `..\bob\made`, "")
			dav("COPY", `..\bob\secret.mp4`, "taken.mp4")
			dav("COPY", "own.mp4", `..\bob\placed.mp4`)
			dav("MOVE", "own.mp4", `..\bob\placed.mp4`)
			dav("MOVE", `..\bob\secret.mp4`, "taken.mp4")
			dav(http.MethodDelete, `..\bob\secret.mp4`, "")
			body, err := os.ReadFile(filepath.Join(disk, "store", "bob", "secret.mp4"))
			require.NoError(t, err, "the other folder's file is there")
			assert.Equal(t, "SECRET", string(body))
			left, err := os.ReadDir(filepath.Join(disk, "store", "bob"))
			require.NoError(t, err)
			require.Len(t, left, 1, "nothing came into the other folder and nothing left it")
			assert.NoFileExists(t, filepath.Join(disk, "store", "alice", "taken.mp4"))
		})
	}
}

// A rule about a folder is asked about both readings, and the stricter answer
// holds: a role's folder exception, an app's lock, a person's lock and an
// encrypted folder are not passed by.
func TestBackslash_NoRuleOfAFolderIsPassedBy(t *testing.T) {
	f := newAppFixture(t, func(c *config.Config) { c.FileLocks = true })
	ctx := context.Background()
	n := winserver.NewNeighbours(t, f.store)
	f.extra[n.Storage.ID] = n.Driver
	testutil.SeedRegularUser(t, f.store, "eve@example.com", "eve-password-1")
	eve, err := f.store.GetUserByEmail(ctx, "eve@example.com")
	require.NoError(t, err)
	token := testutil.NewAPIToken(t, f.store, eve.ID, "read,write,delete")
	do := func(method, rel, body string) (int, string) {
		req, _ := http.NewRequest(method, f.srv.URL+"/dav/near/"+url.PathEscape(rel), strings.NewReader(body))
		req.SetBasicAuth("eve@example.com", token)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	or := func(code int, body string) error {
		if code >= 300 {
			return fmt.Errorf("%d %s", code, body)
		}
		return nil
	}
	n.Holds(t, f.store, eve, func() winserver.Door {
		return winserver.Door{
			Read: func(rel string) (string, error) {
				code, body := do(http.MethodGet, rel, "")
				return body, or(code, body)
			},
			Write:  func(rel, body string) error { return or(do(http.MethodPut, rel, body)) },
			Remove: func(rel string) error { return or(do(http.MethodDelete, rel, "")) },
		}
	})

	until := time.Now().Add(time.Hour)
	require.NoError(t, f.store.PutAppPluginLock(ctx, &model.AppPluginLock{
		StorageID: n.Storage.ID, PathHash: pathkey.Hash(n.Storage.ID, "/bob/secret.txt"), Rel: "bob/secret.txt",
		PluginID: f.installPlayerApp(t), PluginName: "player", Until: &until,
	}))
	_, _, err = filelock.New(f.store).Take(ctx, time.Now(), filelock.Want{
		Place: filelock.At(n.Storage.ID, "alice/own.txt"), Holder: filelock.Holder{UserID: f.adminID(t), Name: "Ada", Client: "api"}, For: time.Hour,
	})
	require.NoError(t, err)
	for _, rel := range []string{"bob/secret.txt", `bob\secret.txt`, "alice/own.txt", `alice\own.txt`} {
		for _, method := range []string{http.MethodPut, http.MethodDelete} {
			code, _ := do(method, rel, "EVE")
			assert.Equal(t, http.StatusLocked, code, "%s %s", method, rel)
		}
	}
	n.Untouched(t)
}

// The other half: on a storage where a backslash is part of a name, the shared
// folder still opens the file it lists.
func TestBackslash_ANameKeepsItsBackslash(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no such name on a Windows disk")
	}
	f := newAppFixture(t, nil)
	f.writeFile(t, `films/a\b.txt`, "ONE NAME")
	f.writeFile(t, `films/a\b..c.txt`, "TWO DOTS")
	link := f.link(t, f.linkTarget(t, "films", ""), share.CreateOpts{})
	for name, want := range map[string]string{`a\b.txt`: "ONE NAME", `a\b..c.txt`: "TWO DOTS"} {
		status, raw := viewerGet(t, freshClient(t), f.srv.URL+"/s/"+link.Token+"/f/"+url.PathEscape(name))
		assert.Equal(t, http.StatusOK, status, name)
		assert.Equal(t, want, raw, name)
	}
}
