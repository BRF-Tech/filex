package coeditclient

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/brf-tech/filex/backend/internal/cliclient"
)

// fake is the relay's routes for one file, as docs/BACKEND.md has them, in
// memory: what the client is told and what it does with it can be bent here as
// no real server would.
type fake struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	folder  bool // an encrypted folder's file
	file    []byte
	sid     string
	doc     string
	key     []byte
	sealed  string
	base    []byte
	entries []wireEntry
	viewer  bool // joiners may only read
	clients int
	socks   map[*websocket.Conn]string
	tickets map[string]string
	saves   int
	saved   uint64

	appends  int
	refuse   func(n int) (status int, code string) // the n-th append
	lose     func(n int) bool                      // its answer is lost
	notReady int
	bend     func(e wireEntry) []wireEntry // what the socket sends of an entry
}

const fakePath = "docs://X/notes.md"

func newFake(t *testing.T, file string) *fake {
	f := &fake{t: t, file: []byte(file), socks: map[*websocket.Conn]string{}, tickets: map[string]string{}}
	f.reset()
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) reset() {
	f.sid, f.doc = strings.Repeat("ab", 16), strings.Repeat("d", 64)
	f.key = []byte(strings.Repeat("k", 32))
}

func (f *fake) client() *cliclient.Client {
	return cliclient.New(cliclient.Conn{URL: f.srv.URL, Token: "t"})
}

func (f *fake) no(w http.ResponseWriter, status int, code string, more ...any) {
	body := map[string]any{"error": code, "message": code}
	for i := 0; i+1 < len(more); i += 2 {
		body[more[i].(string)] = more[i+1]
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fake) add(e wireEntry) uint64 {
	e.Seq, e.At = uint64(len(f.entries)+1), time.Now().UnixMilli()
	f.entries = append(f.entries, e)
	return e.Seq
}

func (f *fake) ticket(client string) string {
	tk := fmt.Sprintf("t%d", len(f.tickets)+1)
	f.tickets[tk] = client
	return tk
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/coedit/ws" {
		f.socket(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/api/files/manager" || r.URL.Path == "/api/files/download" || r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/files/coedit") {
		_, _ = w.Write(f.file)
		return
	}
	var in struct {
		Path, Client, Token, Kind, Sealed string
		E2E                               bool
		Base, Ctr                         uint64
		CT                                []byte
	}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/files/coedit")
	if p != "/join" && p != "/status" {
		if in.Client == "" {
			in.Client, in.Token = r.URL.Query().Get("client"), r.URL.Query().Get("token")
		}
		if in.Token != "secret-"+in.Client {
			f.no(w, 410, "coedit_gone")
			return
		}
	}
	switch p = strings.TrimPrefix(p, "/"+f.sid); {
	case p == "/join":
		if f.notReady > 0 {
			f.notReady--
			f.no(w, 409, "coedit_not_ready")
			return
		}
		f.clients++
		me := Member{Client: fmt.Sprintf("c%d", f.clients+100), User: "u", Name: "Alice", CanEdit: !f.viewer}
		f.add(wireEntry{Kind: kindJoin, Client: me.Client, Member: &me})
		out := map[string]any{
			"session": f.sid, "doc": f.doc, "created": f.base == nil, "me": me, "head": len(f.entries),
			"token": "secret-" + me.Client, "socket": map[string]string{"url": "wss://elsewhere.test/api/coedit/ws", "ticket": f.ticket(me.Client)},
			"limits": map[string]int{"max_entry_bytes": 2 << 20},
		}
		if f.folder {
			out["key_mode"], out["sealed_key"] = "folder", f.sealed
		} else {
			out["key_mode"], out["key"] = "server", f.key
		}
		_ = json.NewEncoder(w).Encode(out)
	case p == "/status":
		_, _ = io.WriteString(w, `{"active":true,"app":"filex-text","members":[{"user":"u","name":"Alice","can_edit":true}],"unsaved":true,"saved_at":5,"saved_by":"Bob"}`)
	case p == "/key":
		f.sealed = in.Sealed
		_, _ = io.WriteString(w, `{}`)
	case p == "/blob/base" && r.Method == http.MethodPut:
		f.base, _ = io.ReadAll(r.Body)
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{}`)
	case p == "/blob/base":
		_, _ = w.Write(f.base)
	case p == "/ticket":
		_ = json.NewEncoder(w).Encode(map[string]string{"ticket": f.ticket(in.Client)})
	case p == "/leave":
		f.add(wireEntry{Kind: kindLeave, Client: in.Client})
		_, _ = io.WriteString(w, `{}`)
	case p == "/append":
		f.appends++
		if f.refuse != nil {
			if status, code := f.refuse(f.appends); status != 0 {
				f.no(w, status, code)
				return
			}
		}
		if in.Base != uint64(len(f.entries)) {
			f.no(w, 409, "coedit_conflict", "head", len(f.entries))
			return
		}
		seq := f.add(wireEntry{Kind: in.Kind, Client: in.Client, Ctr: in.Ctr, CT: in.CT})
		if f.lose != nil && f.lose(f.appends) {
			w.WriteHeader(502)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]uint64{"seq": seq})
	case p == "/save":
		through, _ := strconv.ParseUint(r.URL.Query().Get("through"), 10, 64)
		if through < f.saved {
			f.no(w, 409, "coedit_save_order")
			return
		}
		f.file, _ = io.ReadAll(r.Body)
		f.saved = through
		f.saves++
		f.add(wireEntry{Kind: kindSaved, Client: in.Client, Through: through})
		_ = json.NewEncoder(w).Encode(map[string]any{"saved": true, "path": fakePath, "size": len(f.file)})
	default:
		w.WriteHeader(404)
	}
}

func (f *fake) socket(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	tk := r.URL.Query().Get("ticket")
	client, ok := f.tickets[tk]
	f.tickets[tk] = ""
	f.mu.Unlock()
	if !ok || client == "" {
		w.WriteHeader(401)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	f.mu.Lock()
	f.socks[conn] = client
	f.mu.Unlock()
	var sub struct {
		Type string
		From uint64
	}
	_, raw, err := conn.Read(r.Context())
	if err != nil || json.Unmarshal(raw, &sub) != nil || sub.Type != "subscribe" {
		return
	}
	ctx := conn.CloseRead(r.Context())
	for at := sub.From; ctx.Err() == nil; {
		f.mu.Lock()
		var send []wireEntry
		for ; at < uint64(len(f.entries)); at++ {
			if e := f.entries[at]; f.bend != nil {
				send = append(send, f.bend(e)...)
			} else {
				send = append(send, e)
			}
		}
		f.mu.Unlock()
		for _, e := range send {
			f.frame(conn, map[string]any{"type": "entry", "entry": e})
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *fake) frame(conn *websocket.Conn, v any) {
	raw, _ := json.Marshal(v)
	_ = conn.Write(f.t.Context(), websocket.MessageText, raw)
}

// drop cuts every open socket; say sends all a frame first.
func (f *fake) drop(say map[string]any) {
	f.mu.Lock()
	socks := f.socks
	f.socks = map[*websocket.Conn]string{}
	f.mu.Unlock()
	for c := range socks {
		if say != nil {
			f.frame(c, say)
			continue
		}
		_ = c.CloseNow()
	}
}
