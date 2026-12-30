package handlers_test

// Who may be in an encrypted folder's channel (#630): the folder's readers, in
// their own tenant, inside their own root, and only while that is so. The
// channel says who works on what and when, so a door left open here is a door
// into a folder whose content filex itself cannot read.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// e2eNoteFix is newMTFix with an encrypted folder in each tenant's storage and
// an ordinary one beside it. RBAC is on in alpha's: its member reads what a
// grant says.
type e2eNoteFix struct {
	*mtFix
	grant int64 // the member's grant on alpha://Muhasebe
}

func newE2ENoteFix(t *testing.T, multiTenant bool) *e2eNoteFix {
	t.Helper()
	f := &e2eNoteFix{mtFix: newMTFix(t, multiTenant)}
	ctx := context.Background()
	f.StA.RBACEnabled = true
	require.NoError(t, f.Store.UpdateStorage(ctx, f.StA))
	f.seedFile(t, f.StA, f.RootA, "Muhasebe/"+e2e.MarkerName, `{"v":2}`)
	f.seedFile(t, f.StA, f.RootA, "Gizli/"+e2e.MarkerName, `{"v":2}`)
	f.seedFile(t, f.StA, f.RootA, "Muhasebe/2026/plan.docx", "x")
	f.seedFile(t, f.StA, f.RootA, "Acik/a.txt", "x")
	f.seedFile(t, f.StB, f.RootB, "Muhasebe/"+e2e.MarkerName, `{"v":2}`)
	f.grant = f.allow(t, "Muhasebe")
	f.allow(t, "Acik")
	return f
}

func (f *e2eNoteFix) allow(t *testing.T, dir string) int64 {
	t.Helper()
	g, err := f.Store.CreateFileGrant(context.Background(), &model.FileGrant{
		StorageID: f.StA.ID, PathPrefix: dir, IsDir: true, UserID: f.UserA, Level: model.GrantViewer,
	})
	require.NoError(t, err)
	return g.ID
}

func e2eNoteMsg(path string, ctr int) map[string]any {
	enc := base64.RawURLEncoding.EncodeToString
	return map[string]any{
		"type": "e2e.note", "path": path,
		"key": enc(make([]byte, 8)), "sn": enc(make([]byte, 16)), "ctr": ctr, "ct": enc(make([]byte, 272)),
	}
}

// e2eJoin asks to join and answers "" or the reason it was refused.
func e2eJoin(t *testing.T, conn *websocket.Conn, path string) string {
	t.Helper()
	wsSend(t, conn, map[string]any{"type": "e2e.join", "path": path})
	m := e2eNext(t, conn, "e2e.joined", "e2e.left")
	require.Equal(t, path, m["path"], "the answer echoes the client's own spelling")
	why, _ := m["error"].(string)
	return why
}

// ticketWith mints a socket ticket with a token in the header.
func ticketWith(t *testing.T, base string, header http.Header) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/api/files/ws-ticket", nil)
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
	require.NotEmpty(t, out.Ticket)
	return out.Ticket
}

// e2eNext reads until a frame of one of the types comes.
func e2eNext(t *testing.T, conn *websocket.Conn, types ...string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		require.NoError(t, err, "waiting for %v", types)
		var m map[string]any
		require.NoError(t, json.Unmarshal(data, &m))
		for _, want := range types {
			if m["type"] == want {
				return m
			}
		}
	}
}

// noNoteReaches sends a note as sender and holds that reader does not get it:
// the reader's next answer is to the ping sent after it.
func noNoteReaches(t *testing.T, sender *websocket.Conn, path string, ctr int, reader *websocket.Conn) {
	t.Helper()
	wsSend(t, sender, e2eNoteMsg(path, ctr))
	wsSend(t, sender, map[string]any{"type": "ping"})
	e2eNext(t, sender, "pong") // the server has dealt with the note
	wsSend(t, reader, map[string]any{"type": "ping"})
	m := e2eNext(t, reader, "pong", "e2e.note")
	require.Equal(t, "pong", m["type"], "a note reached somebody who may not hear it: %v", m)
}

func TestE2EJoin_OnlyAReaderOfAnEncryptedFolder(t *testing.T) {
	f := newE2ENoteFix(t, true)
	member := openSocket(t, f.URL, f.A, nil, "")
	require.Empty(t, e2eJoin(t, member, "alpha://Muhasebe"))
	require.Equal(t, "forbidden", e2eJoin(t, member, "alpha://Gizli"), "an encrypted folder with no grant")
	require.Equal(t, "forbidden", e2eJoin(t, member, "alpha://"))
	require.Equal(t, "not_encrypted", e2eJoin(t, member, "alpha://Acik"))
	require.Equal(t, "not_encrypted", e2eJoin(t, member, "alpha://Muhasebe/2026"), "the root, not a folder below it")
	require.Equal(t, "forbidden", e2eJoin(t, member, "alpha://Yok"), "a folder that is not there says no more than one that is")
	require.Equal(t, "not_found", e2eJoin(t, member, "alpha://Acik/../Gizli"))
}

func TestE2ENote_ReachesTheOtherMemberWithTheServersStamp(t *testing.T) {
	f := newE2ENoteFix(t, true)
	member := openSocket(t, f.URL, f.A, nil, "")
	admin := openSocket(t, f.URL, f.AdminA, nil, "")
	require.Empty(t, e2eJoin(t, member, "alpha://Muhasebe"))
	wsSend(t, admin, map[string]any{"type": "e2e.join", "path": "alpha://Muhasebe"})
	joined := e2eNext(t, admin, "e2e.joined")
	require.InDelta(t, time.Now().UnixMilli(), joined["now"], 60_000, "the server's clock")
	members := joined["members"].([]any)
	require.Len(t, members, 1)
	memberConn := members[0].(map[string]any)["conn"]
	require.NotEqual(t, memberConn, joined["conn"])

	// Whatever the sender says about who it is, is not looked at.
	n := e2eNoteMsg("alpha://Muhasebe", 1)
	n["from"] = map[string]any{"conn": 999, "user": 1, "uid": "1", "name": "Somebody Else"}
	n["user"], n["conn"], n["name"] = 1, 999, "Somebody Else"
	wsSend(t, member, n)
	got := e2eNext(t, admin, "e2e.note")
	from := got["from"].(map[string]any)
	require.EqualValues(t, f.UserA, from["user"])
	require.Equal(t, memberConn, from["conn"])
	require.NotEqual(t, "Somebody Else", from["name"])
	require.Equal(t, n["ct"], got["ct"])
	require.NotContains(t, got, "user")
	require.NotContains(t, got, "name")

	// One that is too large is refused to its sender and reaches nobody.
	big := e2eNoteMsg("alpha://Muhasebe", 2)
	big["ct"] = strings.Repeat("A", 2*realtime.E2ENoteMaxSealed)
	wsSend(t, member, big)
	require.Equal(t, "too_large", e2eNext(t, member, "error")["error"])
	wsSend(t, admin, map[string]any{"type": "ping"})
	require.Equal(t, "pong", e2eNext(t, admin, "pong", "e2e.note")["type"])
}

// The room of a folder on screen is one door and the channel another: being in
// the first does not hear, or send in, the second.
func TestE2ENote_NotWithoutJoining(t *testing.T) {
	f := newE2ENoteFix(t, true)
	admin := openSocket(t, f.URL, f.AdminA, nil, "")
	require.Empty(t, e2eJoin(t, admin, "alpha://Muhasebe"))
	member := openSocket(t, f.URL, f.A, nil, "")
	wsSend(t, member, map[string]any{"type": "subscribe", "path": "alpha://Muhasebe"})
	e2eNext(t, member, "presence")

	noNoteReaches(t, member, "alpha://Muhasebe", 1, admin)
	noNoteReaches(t, admin, "alpha://Muhasebe", 1, member)
	require.Equal(t, "forbidden", e2eJoin(t, member, "alpha://Gizli"))
	noNoteReaches(t, member, "alpha://Gizli", 2, admin)
}

func TestE2EJoin_AnotherTenantsFolder(t *testing.T) {
	f := newE2ENoteFix(t, true)
	bravo := openSocket(t, f.URL, f.B, nil, "")
	require.Empty(t, e2eJoin(t, bravo, "bravo://Muhasebe"))
	for door, conn := range map[string]*websocket.Conn{
		"cookie":               openSocket(t, f.URL, f.A, nil, ""),
		"ticket":               openSocket(t, f.URL, wsDialClient(), nil, wsTicket(t, f.mtFix, f.A)),
		"tenant administrator": openSocket(t, f.URL, wsDialClient(), nil, wsTicket(t, f.mtFix, f.AdminA)),
	} {
		require.Equal(t, "not_found", e2eJoin(t, conn, "bravo://Muhasebe"), "%s: as a folder that is not there", door)
		// A folder of the same name in the caller's own tenant is another channel.
		require.Empty(t, e2eJoin(t, conn, "alpha://Muhasebe"), door)
		noNoteReaches(t, conn, "alpha://Muhasebe", 1, bravo)
		noNoteReaches(t, bravo, "bravo://Muhasebe", 1, conn)
	}
}

// A connection held to a folder (an embed's ticket, a `root:` token) joins only
// inside it, whatever its account may read.
func TestE2EJoin_HeldToItsRoot(t *testing.T) {
	f := newE2ENoteFix(t, true)
	f.allow(t, "Gizli")
	token := testutil.NewAPIToken(t, f.Store, f.UserA, "read,root:alpha://Muhasebe")
	header := http.Header{"X-Filex-Token": {token}}
	ticket := ticketWith(t, f.URL, header)

	for door, conn := range map[string]*websocket.Conn{
		"token":  openSocket(t, f.URL, &http.Client{}, header, ""),
		"ticket": openSocket(t, f.URL, &http.Client{}, nil, ticket),
	} {
		require.Empty(t, e2eJoin(t, conn, "alpha://Muhasebe"), door)
		require.Empty(t, e2eJoin(t, conn, "alpha://"), "%s: its own root, spelled from inside it", door)
		require.NotEmpty(t, e2eJoin(t, conn, "alpha://Gizli"), door)
		require.Equal(t, "forbidden", e2eJoin(t, conn, "alpha://../Gizli"), door)
		require.NotEmpty(t, e2eJoin(t, conn, "bravo://Muhasebe"), door)
	}
}

// ── a right that is taken back ──────────────────────────────────────────

// Every way a member can lose the folder ends the membership of a socket that
// stays open: it is told, hears nothing more, cannot send and cannot come back.
func TestE2EMembership_EndsWithTheRight(t *testing.T) {
	restore := handlers.SetE2ERecheckEvery(50 * time.Millisecond)
	defer restore()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		take func(t *testing.T, f *e2eNoteFix)
		want string
	}{
		"the grant is deleted": {func(t *testing.T, f *e2eNoteFix) {
			require.NoError(t, f.Store.DeleteFileGrant(ctx, f.grant))
		}, "forbidden"},
		"the storage goes to another tenant": {func(t *testing.T, f *e2eNoteFix) {
			require.NoError(t, f.Store.UnlinkProviderStorage(ctx, f.ProvA, f.StA.ID))
			require.NoError(t, f.Store.LinkProviderStorage(ctx, f.ProvB, f.StA.ID))
		}, "not_found"},
		"the person goes to another tenant": {func(t *testing.T, f *e2eNoteFix) {
			require.NoError(t, f.Store.SetUserProvider(ctx, f.UserA, f.ProvB, ""))
		}, "not_found"},
		"the storage is switched off": {func(t *testing.T, f *e2eNoteFix) {
			f.StA.Enabled = false
			require.NoError(t, f.Store.UpdateStorage(ctx, f.StA))
		}, "not_found"},
		"another storage takes the name": {func(t *testing.T, f *e2eNoteFix) {
			// The folder is there before the name is: a re-check between the two
			// would find a plain folder and say "not_encrypted".
			f.seedFile(t, f.StA2, f.RootA2, "Muhasebe/"+e2e.MarkerName, `{"v":2}`)
			f.StA.Name = "alpha-old"
			require.NoError(t, f.Store.UpdateStorage(ctx, f.StA))
			f.StA2.Name = "alpha"
			require.NoError(t, f.Store.UpdateStorage(ctx, f.StA2))
		}, "not_found"},
		"the folder is not encrypted any more": {func(t *testing.T, f *e2eNoteFix) {
			_, err := f.SQL.ExecContext(ctx, `DELETE FROM nodes WHERE storage_id = ? AND name = ? AND path LIKE '%Muhasebe/%'`, f.StA.ID, e2e.MarkerName)
			require.NoError(t, err)
		}, "not_encrypted"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newE2ENoteFix(t, true)
			sockets := map[string]*websocket.Conn{
				"cookie": openSocket(t, f.URL, f.A, nil, ""),
				"ticket": openSocket(t, f.URL, wsDialClient(), nil, wsTicket(t, f.mtFix, f.A)),
			}
			for door, conn := range sockets {
				require.Empty(t, e2eJoin(t, conn, "alpha://Muhasebe"), door)
			}
			time.Sleep(200 * time.Millisecond) // several re-checks of a right that stands
			for door, conn := range sockets {
				wsSend(t, conn, map[string]any{"type": "ping"})
				require.Equal(t, "pong", e2eNext(t, conn, "pong", "e2e.left")["type"], "%s: a member that may stay was taken out", door)
			}

			tc.take(t, f)
			for door, conn := range sockets {
				left := e2eNext(t, conn, "e2e.left")
				require.Equal(t, map[string]any{"type": "e2e.left", "path": "alpha://Muhasebe", "error": tc.want}, left, door)
			}
			noNoteReaches(t, sockets["cookie"], "alpha://Muhasebe", 1, sockets["ticket"])
			if name != "another storage takes the name" { // there it is a folder the member may join
				require.Equal(t, tc.want, e2eJoin(t, sockets["ticket"], "alpha://Muhasebe"), "and it stays out")
			}
		})
	}
}

// An administrator's reach is read again too: the socket opened as one.
func TestE2EMembership_EndsWhenAnAdministratorIsDemoted(t *testing.T) {
	restore := handlers.SetE2ERecheckEvery(50 * time.Millisecond)
	defer restore()
	f := newE2ENoteFix(t, true)
	conn := openSocket(t, f.URL, f.AdminA, nil, "")
	require.Empty(t, e2eJoin(t, conn, "alpha://Gizli"))
	u, err := f.Store.GetUserByEmail(context.Background(), "admin@alpha.test")
	require.NoError(t, err)
	_, err = f.SQL.ExecContext(context.Background(), `UPDATE users SET role = ? WHERE id = ?`, model.RoleUser, u.ID)
	require.NoError(t, err)
	require.Equal(t, "forbidden", e2eNext(t, conn, "e2e.left")["error"])
	require.Equal(t, "forbidden", e2eJoin(t, conn, "alpha://Gizli"), "the join does not trust the socket's own copy either")
}

// A membership got with an API token, or with a ticket the token minted, ends
// when the token is deleted or held to another folder.
func TestE2EMembership_EndsWithTheToken(t *testing.T) {
	restore := handlers.SetE2ERecheckEvery(50 * time.Millisecond)
	defer restore()
	ctx := context.Background()
	for name, take := range map[string]func(t *testing.T, f *e2eNoteFix, id int64){
		"deleted": func(t *testing.T, f *e2eNoteFix, id int64) {
			require.NoError(t, f.Store.DeleteAPIToken(ctx, id))
		},
		"held to another folder": func(t *testing.T, f *e2eNoteFix, id int64) {
			require.NoError(t, f.Store.UpdateAPITokenScopes(ctx, id, "read,root:alpha://Acik"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newE2ENoteFix(t, true)
			header := http.Header{"X-Filex-Token": {testutil.NewAPIToken(t, f.Store, f.UserA, "read")}}
			ticket := ticketWith(t, f.URL, header)
			byToken := openSocket(t, f.URL, &http.Client{}, header, "")
			byTicket := openSocket(t, f.URL, &http.Client{}, nil, ticket)
			session := openSocket(t, f.URL, f.A, nil, "")
			for _, conn := range []*websocket.Conn{byToken, byTicket, session} {
				require.Empty(t, e2eJoin(t, conn, "alpha://Muhasebe"))
			}
			tokens, err := f.Store.ListAPITokensByUser(ctx, f.UserA)
			require.NoError(t, err)
			require.Len(t, tokens, 1)
			take(t, f, tokens[0].ID)
			require.Equal(t, "forbidden", e2eNext(t, byToken, "e2e.left")["error"])
			require.Equal(t, "forbidden", e2eNext(t, byTicket, "e2e.left")["error"])
			wsSend(t, session, map[string]any{"type": "ping"})
			require.Equal(t, "pong", e2eNext(t, session, "pong", "e2e.left")["type"], "the person's own session is another credential")
		})
	}
}

// A change made through filex does not wait for the next round.
func TestE2EMembership_EndsAtOnceWhenTheChangeIsAnnounced(t *testing.T) {
	restore := handlers.SetE2ERecheckEvery(time.Hour)
	defer restore()
	f := newE2ENoteFix(t, true)
	member := openSocket(t, f.URL, f.A, nil, "")
	require.Empty(t, e2eJoin(t, member, "alpha://Muhasebe"))
	code, out := doJSON(t, f.AdminA, http.MethodDelete, f.URL+"/api/files/permissions/"+itoa(f.grant), nil)
	require.Equal(t, http.StatusOK, code, "%v", out)
	require.Equal(t, "forbidden", e2eNext(t, member, "e2e.left")["error"])
}

// On a single-tenant install the accounts are the platform's and there is no
// scope to restore: the same questions, the same answers.
func TestE2EJoin_SingleTenant(t *testing.T) {
	f := newE2ENoteFix(t, false)
	conn := openSocket(t, f.URL, wsDialClient(), nil, wsTicket(t, f.mtFix, f.A))
	require.Empty(t, e2eJoin(t, conn, "alpha://Muhasebe"))
	require.Equal(t, "forbidden", e2eJoin(t, conn, "alpha://Gizli"))
	require.Empty(t, e2eJoin(t, conn, "bravo://Muhasebe"), "one instance, one boundary")
}
