package handlers_test

// What an open socket hears - a folder's changes, who else is in it, a whole
// tree's changes - is asked about again for as long as it stays open
// (handlers/ws_members.go).

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// tapped is a socket whose frames are read as they come, so a test can wait
// for one without closing the socket when none does.
type tapped struct {
	conn   *websocket.Conn
	frames chan map[string]any
}

func tap(t *testing.T, base string, c *http.Client, header http.Header, ticket string) *tapped {
	t.Helper()
	w := &tapped{conn: openSocket(t, base, c, header, ticket), frames: make(chan map[string]any, 1024)}
	go func() {
		defer close(w.frames)
		for {
			_, data, err := w.conn.Read(context.Background())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(data, &m) == nil {
				w.frames <- m
			}
		}
	}()
	return w
}

// next is the next frame of one of the types within d, or nil.
func (w *tapped) next(d time.Duration, types ...string) map[string]any {
	end := time.After(d)
	for {
		select {
		case m, ok := <-w.frames:
			if !ok {
				return nil
			}
			for _, typ := range types {
				if m["type"] == typ {
					return m
				}
			}
		case <-end:
			return nil
		}
	}
}

// heard is everything that came before the answer to a ping sent now.
func (w *tapped) heard(t *testing.T) []map[string]any {
	t.Helper()
	wsSend(t, w.conn, map[string]any{"type": "ping"})
	var out []map[string]any
	for {
		m := w.next(10*time.Second, "pong", "change", "tree_change", "presence", "error", "watching")
		require.NotNil(t, m, "the socket was closed or answers nothing")
		if m["type"] == "pong" {
			return out
		}
		out = append(out, m)
	}
}

// listen subscribes to path and watches it, and waits for both answers.
func (w *tapped) listen(t *testing.T, path string) {
	t.Helper()
	wsSend(t, w.conn, map[string]any{"type": "subscribe", "path": path})
	require.NotNil(t, w.next(10*time.Second, "presence"), "subscribe to %s", path)
	wsSend(t, w.conn, map[string]any{"type": "watch", "paths": []string{path}})
	ack := w.next(10*time.Second, "watching")
	require.Equal(t, []string{path}, anyStrings(ack["roots"]))
}

// memberFix is newMTFix with RBAC on in alpha's storage and the member let into
// one folder of it by a grant, and an operator's socket on the same folder that
// shows a change really was announced.
type memberFix struct {
	*mtFix
	grant   int64
	control *tapped
}

const memberDir = "alpha://Proje"

func newMemberFix(t *testing.T) *memberFix {
	t.Helper()
	f := &memberFix{mtFix: newMTFix(t, true)}
	ctx := context.Background()
	f.StA.RBACEnabled = true
	require.NoError(t, f.Store.UpdateStorage(ctx, f.StA))
	f.seedFile(t, f.StA, f.RootA, "Proje/a.txt", "x")
	f.seedFile(t, f.StA, f.RootA, "Diger/a.txt", "x")
	f.grant = f.allow(t)
	f.control = tap(t, f.URL, f.Super, nil, "")
	f.control.listen(t, memberDir)
	return f
}

func (f *memberFix) allow(t *testing.T) int64 {
	t.Helper()
	g, err := f.Store.CreateFileGrant(context.Background(), &model.FileGrant{
		StorageID: f.StA.ID, PathPrefix: "Proje", IsDir: true, UserID: f.UserA, Level: model.GrantViewer,
	})
	require.NoError(t, err)
	return g.ID
}

// change makes a folder as the operator and waits until it was announced.
func (f *memberFix) change(t *testing.T, name string) {
	t.Helper()
	code, out := doJSON(t, f.Super, http.MethodPost, f.URL+"/api/files/manager?action=newfolder",
		map[string]any{"path": memberDir, "name": name})
	require.Equal(t, http.StatusOK, code, "%v", out)
	f.control.hears(t, "the operator", name)
}

// hears waits until the new folder name came through both the room and the
// watch, in whichever order: the two are sent on their own.
func (w *tapped) hears(t *testing.T, door, name string) {
	t.Helper()
	room, tree := false, false
	for !room || !tree {
		m := w.next(10*time.Second, "change", "tree_change")
		require.NotNil(t, m, "%s: %s was not announced (room %v, watch %v)", door, name, room, tree)
		if m["type"] == "tree_change" {
			tree = true
		} else if m["name"] == name {
			room = true
		}
	}
}

func (f *memberFix) token(t *testing.T, scopes string) (http.Header, int64) {
	t.Helper()
	h := http.Header{"X-Filex-Token": {testutil.NewAPIToken(t, f.Store, f.UserA, scopes)}}
	toks, err := f.Store.ListAPITokensByUser(context.Background(), f.UserA)
	require.NoError(t, err)
	require.Len(t, toks, 1)
	return h, toks[0].ID
}

func (f *memberFix) ticketFor(t *testing.T, header http.Header) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.URL+"/api/files/ws-ticket", nil)
	require.NoError(t, err)
	req.Header = header.Clone()
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		Ticket string `json:"ticket"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out.Ticket
}

// silenced holds that w hears nothing of a change made now, neither through
// its room nor through its watch, and that its socket is still open.
func (f *memberFix) silenced(t *testing.T, door string, w *tapped, name string) {
	t.Helper()
	f.change(t, name)
	time.Sleep(300 * time.Millisecond) // a merged frame would come by now
	for _, m := range w.heard(t) {
		assert.NotContains(t, []any{"change", "tree_change", "presence"}, m["type"], "%s: heard %v", door, m)
	}
}

// told waits until w was told that it lost both the room and the watch.
func told(t *testing.T, door string, w *tapped, path, reason string) {
	t.Helper()
	room, watch := false, false
	for !room || !watch {
		m := w.next(3*time.Second, "error", "watching")
		if m == nil {
			t.Errorf("%s: not told (room %v, watch %v)", door, room, watch)
			return
		}
		switch m["type"] {
		case "error":
			assert.Equal(t, map[string]any{"type": "error", "path": path, "error": reason}, m, door)
			room = true
		case "watching":
			assert.Empty(t, m["roots"], door)
			assert.Equal(t, map[string]string{path: reason}, watchRefusals(m), door)
			watch = true
		}
	}
}

// Every way to lose a folder ends what an open socket hears of it, by the
// session's door and by a ticket's.
func TestWSMembership_EndsWithTheRight(t *testing.T) {
	restore := handlers.SetWSMembersRecheckEvery(50 * time.Millisecond)
	defer restore()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		take   func(t *testing.T, f *memberFix)
		reason string
	}{
		"the grant is deleted": {func(t *testing.T, f *memberFix) {
			require.NoError(t, f.Store.DeleteFileGrant(ctx, f.grant))
		}, "forbidden"},
		"the storage goes to another tenant": {func(t *testing.T, f *memberFix) {
			require.NoError(t, f.Store.UnlinkProviderStorage(ctx, f.ProvA, f.StA.ID))
			require.NoError(t, f.Store.LinkProviderStorage(ctx, f.ProvB, f.StA.ID))
		}, "not_found"},
		"the person goes to another tenant": {func(t *testing.T, f *memberFix) {
			require.NoError(t, f.Store.SetUserProvider(ctx, f.UserA, f.ProvB, ""))
		}, "not_found"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemberFix(t)
			sockets := map[string]*tapped{
				"cookie": tap(t, f.URL, f.A, nil, ""),
				"ticket": tap(t, f.URL, wsDialClient(), nil, wsTicket(t, f.mtFix, f.A)),
			}
			for _, w := range sockets {
				w.listen(t, memberDir)
			}
			time.Sleep(200 * time.Millisecond) // several rounds of a right that stands
			f.change(t, "once")
			for door, w := range sockets {
				w.hears(t, door, "once")
			}
			tc.take(t, f)
			for door, w := range sockets {
				told(t, door, w, memberDir, tc.reason)
			}
			for door, w := range sockets {
				f.silenced(t, door, w, "after-"+door)
				// Asking again is refused, not let in by what the socket knew
				// when it opened.
				wsSend(t, w.conn, map[string]any{"type": "subscribe", "path": memberDir})
				m := w.next(5*time.Second, "error", "presence")
				assert.Equal(t, "error", m["type"], "%s: %v", door, m)
				wsSend(t, w.conn, map[string]any{"type": "watch", "paths": []string{memberDir}})
				m = w.next(5*time.Second, "watching")
				assert.Empty(t, m["roots"], door)
			}
		})
	}
}

// Somebody who lost the folder is not shown to the people still in it.
func TestWSMembership_LeavesThePresenceStrip(t *testing.T) {
	restore := handlers.SetWSMembersRecheckEvery(50 * time.Millisecond)
	defer restore()
	f := newMemberFix(t)
	w := tap(t, f.URL, f.A, nil, "")
	w.listen(t, memberDir)
	m := f.control.next(5*time.Second, "presence")
	require.Len(t, m["users"], 1)
	require.NoError(t, f.Store.DeleteFileGrant(context.Background(), f.grant))
	m = f.control.next(5*time.Second, "presence")
	require.NotNil(t, m, "the strip still shows somebody who may not be here")
	require.Empty(t, m["users"])
}

// A role is read again: the socket opened as an administrator.
func TestWSMembership_EndsWhenAnAdministratorIsDemoted(t *testing.T) {
	restore := handlers.SetWSMembersRecheckEvery(50 * time.Millisecond)
	defer restore()
	f := newMemberFix(t)
	w := tap(t, f.URL, f.AdminA, nil, "")
	w.listen(t, memberDir)
	_, err := f.SQL.ExecContext(context.Background(), `UPDATE users SET role = ? WHERE email = ?`, model.RoleUser, "admin@alpha.test")
	require.NoError(t, err)
	told(t, "cookie", w, memberDir, "forbidden")
	f.silenced(t, "cookie", w, "after")
	wsSend(t, w.conn, map[string]any{"type": "subscribe", "path": memberDir})
	require.Equal(t, "error", w.next(5*time.Second, "error", "presence")["type"], "the socket's own copy of the role is not trusted")
}

// What a token opened, directly or through a ticket, ends with the token, and
// is held to the token's folder and verbs as they are now.
func TestWSMembership_EndsWithTheToken(t *testing.T) {
	restore := handlers.SetWSMembersRecheckEvery(50 * time.Millisecond)
	defer restore()
	ctx := context.Background()
	for name, take := range map[string]func(t *testing.T, f *memberFix, id int64){
		"deleted": func(t *testing.T, f *memberFix, id int64) {
			require.NoError(t, f.Store.DeleteAPIToken(ctx, id))
		},
		"held to another folder": func(t *testing.T, f *memberFix, id int64) {
			require.NoError(t, f.Store.UpdateAPITokenScopes(ctx, id, "read,root:alpha://Diger"))
		},
		"not for reading any more": func(t *testing.T, f *memberFix, id int64) {
			require.NoError(t, f.Store.UpdateAPITokenScopes(ctx, id, "mcp"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMemberFix(t)
			header, id := f.token(t, "read")
			byToken := tap(t, f.URL, &http.Client{}, header, "")
			byTicket := tap(t, f.URL, &http.Client{}, nil, f.ticketFor(t, header))
			session := tap(t, f.URL, f.A, nil, "")
			for _, w := range []*tapped{byToken, byTicket, session} {
				w.listen(t, memberDir)
			}
			take(t, f, id)
			told(t, "token", byToken, memberDir, "forbidden")
			told(t, "ticket", byTicket, memberDir, "forbidden")
			f.silenced(t, "token", byToken, "one")
			f.silenced(t, "ticket", byTicket, "two")
			require.NotNil(t, session.next(5*time.Second, "change"), "the person's own session is another credential")
		})
	}
}

// A change made through filex does not wait for the next round.
func TestWSMembership_EndsAtOnceWhenTheChangeIsAnnounced(t *testing.T) {
	restore := handlers.SetWSMembersRecheckEvery(time.Hour)
	defer restore()
	f := newMemberFix(t)
	w := tap(t, f.URL, f.A, nil, "")
	w.listen(t, memberDir)
	code, out := doJSON(t, f.AdminA, http.MethodDelete, f.URL+"/api/files/permissions/"+itoa(f.grant), nil)
	require.Equal(t, http.StatusOK, code, "%v", out)
	told(t, "cookie", w, memberDir, "forbidden")
	f.silenced(t, "cookie", w, "after")
}

// A folder given back is heard again without the client asking, and the client
// is told to look at it: it heard nothing in between.
func TestWSMembership_ComesBackWithTheRight(t *testing.T) {
	restore := handlers.SetWSMembersRecheckEvery(50 * time.Millisecond)
	defer restore()
	f := newMemberFix(t)
	w := tap(t, f.URL, f.A, nil, "")
	w.listen(t, memberDir)
	require.NoError(t, f.Store.DeleteFileGrant(context.Background(), f.grant))
	told(t, "cookie", w, memberDir, "forbidden")
	f.change(t, "missed")
	f.allow(t)
	var room, tree, ack bool
	for !room || !tree || !ack {
		m := w.next(5*time.Second, "change", "tree_change", "watching")
		require.NotNil(t, m, "room %v, tree %v, ack %v", room, tree, ack)
		switch m["type"] {
		case "change":
			require.Equal(t, "modify", m["action"])
			require.NotContains(t, m, "name")
			room = true
		case "tree_change":
			require.Equal(t, true, m["overflow"], "a mirror looks at everything again: %v", m)
			tree = true
		case "watching":
			require.Equal(t, []string{memberDir}, anyStrings(m["roots"]))
			ack = true
		}
	}
	f.change(t, "heard")
	w.hears(t, "cookie", "heard")
}
