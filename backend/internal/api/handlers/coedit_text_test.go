package handlers_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/testutil/sealedtest"
)

// Editing a text together, and what the relay learned with it (#630): the
// file's lock, a renamed file, a folder's new key, who is in a file.
//
// All red before: /api/files/coedit was not there, a mounted drive opened a
// file that was being edited, a renamed file's save answered 404, and nobody
// joined a session with unsaved work once the folder's key had changed.

func (f *appFixture) call(t *testing.T, c *http.Client, method, at string, body io.Reader) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, f.srv.URL+at, body)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
	require.NoError(t, err)
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	out := map[string]any{}
	if json.Unmarshal(raw, &out) != nil {
		out["raw"] = string(raw)
	}
	return res.StatusCode, out
}

// texter is a member of a text's session.
type texter struct {
	f                  *appFixture
	c                  *http.Client
	sid, client, token string
	ticket             string
	ctr                int
	out                map[string]any
}

func (f *appFixture) text(t *testing.T, c *http.Client, body map[string]any) (int, *texter, map[string]any) {
	t.Helper()
	code, out := f.call(t, c, http.MethodPost, "/api/files/coedit/join", jsonBody(body))
	if code != http.StatusOK {
		return code, nil, out
	}
	x := &texter{f: f, c: c, out: out}
	x.sid, x.client, x.token = memberOf(t, out)
	x.ticket = out["socket"].(map[string]any)["ticket"].(string)
	if out["created"] == true {
		if out["key_mode"] == "folder" {
			code, got := x.post(t, "key", map[string]any{"sealed": "under-old"})
			require.Equal(t, http.StatusOK, code, got)
		}
		code, got := f.call(t, c, http.MethodPut, x.at("blob/base", nil), strings.NewReader("sealed base"))
		require.Equal(t, http.StatusCreated, code, got)
	}
	return code, x, out
}

func (x *texter) at(what string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("client", x.client)
	q.Set("token", x.token)
	return "/api/files/coedit/" + x.sid + "/" + what + "?" + q.Encode()
}

func (x *texter) post(t *testing.T, what string, m map[string]any) (int, map[string]any) {
	t.Helper()
	m["client"], m["token"] = x.client, x.token
	return x.f.call(t, x.c, http.MethodPost, "/api/files/coedit/"+x.sid+"/"+what, jsonBody(m))
}

func (x *texter) write(t *testing.T, base any) (int, map[string]any) {
	t.Helper()
	x.ctr++
	return x.post(t, "append", map[string]any{"kind": "text", "base": base, "ctr": x.ctr, "ct": base64.StdEncoding.EncodeToString([]byte("sealed"))})
}

func (x *texter) save(t *testing.T, through any, body string, e2e bool) (int, map[string]any) {
	t.Helper()
	q := url.Values{"through": {fmt.Sprint(through)}}
	if e2e {
		q.Set("e2e", "1")
	}
	return x.f.call(t, x.c, http.MethodPut, x.at("save", q), strings.NewReader(body))
}

func (f *appFixture) rename(t *testing.T, dir, item, name string) {
	t.Helper()
	code, out := f.call(t, f.admin, http.MethodPost, "/api/files/manager?q=rename&path="+url.QueryEscape(dir), jsonBody(map[string]any{"path": dir, "item": item, "name": name}))
	require.Less(t, code, 300, out)
}

func (f *appFixture) lockFile(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	return f.call(t, f.admin, http.MethodPost, "/api/files/locks", jsonBody(map[string]any{"path": path, "client": "mount", "label": "PC"}))
}

func withLocks(c *config.Config) { c.FileLocks = true }

func TestText_IsEditedTogetherWithoutAnApp(t *testing.T) {
	f := newAppFixture(t, nil)
	f.writeFile(t, "docs/a.md", "v1")
	f.writeFile(t, "docs/a.png", "not a text")
	f.writeFile(t, "docs/big.txt", strings.Repeat("x", 5<<20+1))

	code, a, out := f.text(t, f.admin, map[string]any{"path": "main://docs/a.md"})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "server", out["key_mode"])
	assert.Equal(t, true, out["me"].(map[string]any)["can_edit"])
	code, b, out := f.text(t, f.admin, map[string]any{"path": "main://docs/a.md"})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, a.sid, b.sid)

	head := out["head"]
	code, out = a.write(t, head)
	require.Equal(t, http.StatusOK, code, out)
	code, got := b.write(t, head)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "coedit_conflict", got["error"])
	assert.Equal(t, out["seq"], got["head"], "on top of what landed")
	code, out = b.write(t, got["head"])
	require.Equal(t, http.StatusOK, code, out)
	code, got = a.post(t, "append", map[string]any{"kind": "changes", "base": out["seq"], "ctr": 9, "ct": "eA=="})
	assert.Equal(t, http.StatusBadRequest, code, got)

	code, out = f.call(t, f.admin, http.MethodPost, "/api/files/coedit/join", jsonBody(map[string]any{"path": "main://docs/a.png"}))
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	assert.Equal(t, "coedit_not_text", out["error"])
	code, out = f.call(t, f.admin, http.MethodPost, "/api/files/coedit/join", jsonBody(map[string]any{"path": "main://docs/big.txt"}))
	assert.Equal(t, http.StatusRequestEntityTooLarge, code)
	assert.Equal(t, "coedit_too_large", out["error"])
}

func TestText_ASaveSaysWhatItHoldsAndNeverHidesAnothersVersion(t *testing.T) {
	f := newAppFixture(t, nil)
	f.writeFile(t, "docs/a.md", "v1")
	_, a, out := f.text(t, f.admin, map[string]any{"path": "main://docs/a.md"})
	code, one := a.write(t, out["head"])
	require.Equal(t, http.StatusOK, code, one)
	code, two := a.write(t, one["seq"])
	require.Equal(t, http.StatusOK, code, two)

	code, out = f.call(t, f.admin, http.MethodGet, "/api/files/coedit/status?path=main://docs/a.md", nil)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, true, out["active"])
	assert.Equal(t, true, out["unsaved"])
	assert.Equal(t, "filex-text", out["app"])
	assert.Len(t, out["members"], 1)
	assert.NotContains(t, out, "saved_at")

	code, out = a.save(t, two["seq"], "v2", false)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "main://docs/a.md", out["path"])
	assert.Equal(t, "v2", f.readFile(t, "docs/a.md"))
	code, out = a.save(t, one["seq"], "older", false)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "coedit_save_order", out["error"])
	assert.Equal(t, "v2", f.readFile(t, "docs/a.md"), "a member that is behind overwrites nothing")
	_, out = f.call(t, f.admin, http.MethodGet, "/api/files/coedit/status?path=main://docs/a.md", nil)
	assert.Equal(t, false, out["unsaved"])
	assert.NotEmpty(t, out["saved_by"])
	assert.NotZero(t, out["saved_at"])

	f.writeFile(t, "docs/a.md", "from another program")
	outside := f.readFile(t, "docs/a.md")
	code, out = a.save(t, two["seq"], "v3", false)
	require.Equal(t, http.StatusOK, code, out)
	copyName, _ := out["conflict"].(string)
	require.NotEmpty(t, copyName, out)
	assert.Equal(t, outside, f.readFile(t, "docs/a.md"), "the version from outside stays")
	assert.Equal(t, "v3", f.readFile(t, "docs/"+copyName))
	code, out = a.save(t, two["seq"], "v4", false)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, copyName, out["conflict"], "and the next save goes to the same copy")
	assert.Equal(t, "v4", f.readFile(t, "docs/"+copyName))
}

func TestText_ASessionHasTheFileAndAnotherProgramKeepsItsOwn(t *testing.T) {
	f := newAppFixture(t, withLocks)
	f.installCoEditApp(t)
	f.writeFile(t, "docs/a.md", "v1")
	f.writeFile(t, "docs/b.md", "v1")
	f.writeFile(t, "docs/c.sketch", "v1")

	_, a, _ := f.text(t, f.admin, map[string]any{"path": "main://docs/a.md"})
	code, out := f.lockFile(t, "main://docs/a.md")
	assert.Equal(t, http.StatusLocked, code, "a mounted drive while the session is on: %v", out)
	code, out = a.post(t, "leave", map[string]any{})
	require.Equal(t, http.StatusOK, code, out)
	code, out = f.lockFile(t, "main://docs/a.md")
	assert.Equal(t, http.StatusOK, code, "once everybody has left: %v", out)

	code, out = f.lockFile(t, "main://docs/b.md")
	require.Equal(t, http.StatusOK, code, out)
	code, _, out = f.text(t, f.admin, map[string]any{"path": "main://docs/b.md"})
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "coedit_locked", out["error"])
	assert.NotEmpty(t, out["message"])
	assert.NotEmpty(t, out["holder"])

	// An app's page is answered as it always was, unless it asks.
	code, out = f.lockFile(t, "main://docs/c.sketch")
	require.Equal(t, http.StatusOK, code, out)
	code, out = f.co(t, http.MethodPost, "join", jsonBody(map[string]any{"path": "main://docs/c.sketch", "lock": true}))
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "coedit_locked", out["error"])
	code, _, out = f.join(t, "main://docs/c.sketch")
	assert.Equal(t, http.StatusOK, code, out)
}

func TestText_ARenamedFileTakesItsSessionAlong(t *testing.T) {
	f := newAppFixture(t, withLocks)
	f.writeFile(t, "docs/a.md", "v1")
	_, a, out := f.text(t, f.admin, map[string]any{"path": "main://docs/a.md"})
	doc := out["doc"]
	code, one := a.write(t, out["head"])
	require.Equal(t, http.StatusOK, code, one)

	f.rename(t, "main://docs", "main://docs/a.md", "b.md")
	f.writeFile(t, "docs/a.md", "somebody else's")
	code, b, out := f.text(t, f.admin, map[string]any{"path": "main://docs/b.md"})
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, a.sid, b.sid, "whoever opens the new name joins the same session")
	assert.Equal(t, doc, out["doc"], "and opens its key by the name it was sealed for")
	code, out = a.save(t, one["seq"], "v2", false)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "main://docs/b.md", out["path"])
	assert.Equal(t, "v2", f.readFile(t, "docs/b.md"))
	assert.Equal(t, "somebody else's", f.readFile(t, "docs/a.md"))
	code, out = f.lockFile(t, "main://docs/b.md")
	assert.Equal(t, http.StatusLocked, code, out)

	f.rename(t, "main://", "main://docs", "papers")
	code, out = b.save(t, one["seq"], "v3", false)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "v3", f.readFile(t, "papers/b.md"))
}

func TestCoEdit_AnAppsSaveByTheOldNameReachesTheRenamedFile(t *testing.T) {
	f := newAppFixture(t, nil)
	f.installCoEditApp(t)
	f.writeFile(t, "docs/a.sketch", "v1")
	_, a, _ := f.join(t, "main://docs/a.sketch")
	require.Equal(t, http.StatusCreated, f.putBase(t, a, "base"))
	f.rename(t, "main://docs", "main://docs/a.sketch", "b.sketch")
	f.writeFile(t, "docs/a.sketch", "somebody else's")
	q := url.Values{"path": {"main://docs/a.sketch"}, "coedit": {a.Session}, "client": {a.Client}, "token": {a.Token}, "through": {"1"}}
	code, out := f.uiSave(t, "sketch", "editor", q.Encode(), "v2")
	require.Equal(t, http.StatusOK, code, out)
	assert.Contains(t, out, "docs/b.sketch")
	assert.Equal(t, "v2", f.readFile(t, "docs/b.sketch"))
	assert.Equal(t, "somebody else's", f.readFile(t, "docs/a.sketch"))
}

// socket reads a member's frames until one of the wanted type.
func (x *texter) socket(t *testing.T, ctx context.Context) func(typ string) map[string]any {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(x.f.srv.URL, "http")+"/api/coedit/ws?ticket="+x.ticket, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return func(typ string) map[string]any {
		t.Helper()
		for {
			_, data, err := conn.Read(ctx)
			require.NoError(t, err)
			var m map[string]any
			require.NoError(t, json.Unmarshal(data, &m))
			if m["type"] == typ {
				return m
			}
		}
	}
}

func TestText_WhoeverLosesTheirRightsIsOutWithin15Seconds(t *testing.T) {
	f := newAppFixture(t, nil)
	f.writeFile(t, "docs/a.md", "v1")
	person, _, grant := f.loginRegular(t, "gone", "editor")
	code, a, out := f.text(t, person, map[string]any{"path": "main://docs/a.md"})
	require.Equal(t, http.StatusOK, code, out)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	next := a.socket(t, ctx)
	require.NoError(t, f.store.DeleteFileGrant(ctx, grant))
	began := time.Now()
	assert.Equal(t, "revoked", next("ended")["reason"])
	assert.Less(t, time.Since(began), 16*time.Second)
	code, out = a.write(t, 1)
	assert.Equal(t, http.StatusGone, code, out)
}

func TestRekey_WhoJoinsAfterTheFolderKeyChangedFindsTheUnsavedWork(t *testing.T) {
	f := newAppFixture(t, nil)
	f.markEncrypted(t, f.st, f.root, "kasa")
	f.writeFile(t, "kasa/a.md", sketchCiphertext)
	join := map[string]any{"path": "main://kasa/a.md", "e2e": true}
	code, out := f.call(t, f.admin, http.MethodPost, "/api/files/coedit/join", jsonBody(map[string]any{"path": "main://kasa/a.md"}))
	assert.Equal(t, http.StatusForbidden, code, "without the folder's key: %v", out)
	code, a, out := f.text(t, f.admin, join)
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, "folder", out["key_mode"])
	code, one := a.write(t, out["head"])
	require.Equal(t, http.StatusOK, code, one)
	code, out = a.save(t, one["seq"], "plaintext", true)
	assert.Equal(t, http.StatusUnprocessableEntity, code, out)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	next := a.socket(t, ctx)
	folder := map[string]any{"path": "main://kasa"}
	code, out = f.call(t, f.admin, http.MethodPost, "/api/files/coedit/rekey/ask", jsonBody(folder))
	require.Equal(t, http.StatusOK, code, out)
	require.Len(t, out["sessions"], 1)
	assert.NotZero(t, next("rekey")["until_ms"])
	code, out = f.call(t, f.admin, http.MethodPost, "/api/files/coedit/rekey/close", jsonBody(folder))
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "rekeyed", next("ended")["reason"])
	kept := out["sessions"].([]any)[0].(map[string]any)
	assert.Equal(t, true, kept["unsaved"])
	assert.Equal(t, "under-old", kept["sealed_key"])

	// The page writes the file's header again, under the new key.
	p := filepath.Join(f.root, "kasa", "a.md")
	stamp := func() string {
		fi, err := os.Stat(p)
		require.NoError(t, err)
		return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixMilli())
	}
	from := stamp()
	require.NoError(t, os.WriteFile(p, []byte(sealedtest.File("under the new key", 40)), 0o644))
	require.NoError(t, os.Chtimes(p, time.Now(), time.Now().Add(3*time.Second)))

	code, _, out = f.text(t, f.admin, join)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "coedit_not_ready", out["error"], "until the session has its new key")
	reseal := func(was, from string) (int, map[string]any) {
		return f.call(t, f.admin, http.MethodPost, "/api/files/coedit/rekey/"+a.sid+"/reseal",
			jsonBody(map[string]any{"was": was, "sealed": "under-new", "file": map[string]any{"from": from, "to": stamp()}}))
	}
	code, out = reseal("another", from)
	assert.Equal(t, http.StatusConflict, code)
	assert.Equal(t, "coedit_key_changed", out["error"])
	code, out = reseal("under-old", "1:1")
	assert.Equal(t, http.StatusConflict, code, "over a version the session does not hold: %v", out)
	code, out = reseal("under-old", from)
	require.Equal(t, http.StatusOK, code, out)

	code, b, out := f.text(t, f.admin, join)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, a.sid, b.sid)
	assert.Equal(t, "under-new", out["sealed_key"])
	code, out = b.save(t, one["seq"], sketchCiphertext, true)
	require.Equal(t, http.StatusOK, code, out)

	reader, _, _ := f.loginRegular(t, "reader", "viewer")
	code, out = f.call(t, reader, http.MethodPost, "/api/files/coedit/rekey/close", jsonBody(folder))
	assert.Equal(t, http.StatusNotFound, code, "somebody who may not see the folder: %v", out)
	f.writeFile(t, "docs/a.md", "v1")
	code, out = f.call(t, reader, http.MethodPost, "/api/files/coedit/rekey/close", jsonBody(map[string]any{"path": "main://docs"}))
	assert.Equal(t, http.StatusForbidden, code, "or only read it: %v", out)
}
