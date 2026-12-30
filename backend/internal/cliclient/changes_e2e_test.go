package cliclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// e2eStreamServer answers the watch and the encrypted folders' channel: every
// join is accepted except docs://No, every note comes back as another member's.
type e2eStreamServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	got  []string // "e2e.join docs://x", in order
	conn *websocket.Conn
}

func newE2EStreamServer(t *testing.T) *e2eStreamServer {
	s := &e2eStreamServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/files/ws-ticket" {
			_, _ = w.Write([]byte(`{"ticket":"t1"}`))
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		s.mu.Lock()
		s.conn = c
		s.mu.Unlock()
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			typ, _ := m["type"].(string)
			path, _ := m["path"].(string)
			var answer map[string]any
			switch typ {
			case "watch":
				answer = map[string]any{"type": "watching", "roots": m["paths"]}
			case "e2e.join":
				answer = map[string]any{"type": "e2e.joined", "path": path, "conn": 7, "now": 1234, "members": []any{map[string]any{"conn": 3, "user": 9, "uid": "9", "name": "Ayse"}}}
				if path == "docs://No" {
					answer = map[string]any{"type": "e2e.left", "path": path, "error": "forbidden"}
				}
			case "e2e.note":
				answer = m
				answer["from"] = map[string]any{"conn": 3, "user": 9, "uid": "9", "name": "Ayse"}
			}
			if typ != "watch" {
				s.mu.Lock()
				s.got = append(s.got, typ+" "+path)
				s.mu.Unlock()
			}
			if answer != nil {
				raw, _ := json.Marshal(answer)
				_ = c.Write(r.Context(), websocket.MessageText, raw)
			}
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *e2eStreamServer) heard() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

func TestChangeStreamE2EChannel(t *testing.T) {
	s := newE2EStreamServer(t)
	var mu sync.Mutex
	var joined []E2EJoined
	var left []string
	var notes []E2ENote
	stream := (&streamRec{}).stream(&Client{BaseURL: s.srv.URL, Token: "tok", HTTP: s.srv.Client()})
	stream.OnE2EJoined = func(j E2EJoined) { mu.Lock(); joined = append(joined, j); mu.Unlock() }
	stream.OnE2ELeft = func(p, why string) { mu.Lock(); left = append(left, p+" "+why); mu.Unlock() }
	stream.OnE2ENote = func(n E2ENote) { mu.Lock(); notes = append(notes, n); mu.Unlock() }
	count := func(n *int, of func() int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return of() >= *n }
	}
	one, two := 1, 2

	note := E2ENote{Path: "docs://A", Key: "k", SN: "s", Ctr: 1<<40 + 1, CT: "c"}
	require.ErrorIs(t, stream.SendE2ENote(note), ErrNotLive)
	stream.SetE2EFolders([]string{"docs://A"}) // before there is a connection
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	eventually(t, "the first join", count(&one, func() int { return len(joined) }))
	mu.Lock()
	require.Equal(t, E2EJoined{Path: "docs://A", Conn: 7, Now: 1234, Members: []E2EMember{{Conn: 3, User: 9, UID: "9", Name: "Ayse"}}}, joined[0])
	mu.Unlock()

	require.NoError(t, stream.SendE2ENote(note))
	eventually(t, "the note", count(&one, func() int { return len(notes) }))
	want := note
	want.From = E2EMember{Conn: 3, User: 9, UID: "9", Name: "Ayse"}
	mu.Lock()
	require.Equal(t, want, notes[0])
	mu.Unlock()

	// A refused folder is told once and not asked for again by a reconnect.
	stream.SetE2EFolders([]string{"docs://A", "docs://No"})
	eventually(t, "the refusal", count(&one, func() int { return len(left) }))
	require.Error(t, stream.SendE2ENote(E2ENote{Path: "docs://No"}))
	s.mu.Lock()
	_ = s.conn.CloseNow()
	s.mu.Unlock()
	eventually(t, "the join after a reconnect", count(&two, func() int { return len(joined) }))
	require.Equal(t, []string{"e2e.join docs://A", "e2e.note docs://A", "e2e.join docs://No", "e2e.join docs://A"}, s.heard())

	stream.SetE2EFolders(nil)
	eventually(t, "the leave", func() bool { h := s.heard(); return h[len(h)-1] == "e2e.leave docs://A" })
	require.Error(t, stream.SendE2ENote(note))
	mu.Lock()
	require.Equal(t, []string{"docs://No forbidden"}, left)
	mu.Unlock()
	time.Sleep(10 * time.Millisecond)
}
