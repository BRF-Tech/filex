package coeditclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/textot"
)

const (
	// maxText is the largest text edited together, and maxStored what it can
	// come to in an encrypted folder.
	maxText   = 5 << 20
	maxStored = maxText + maxText/64 + 4096
	// maxAnswer is the most a small answer may be.
	maxAnswer = 1 << 20
	// maxSealed is the most a session's base may be.
	maxSealed = maxStored + 4096
)

var (
	// ErrLocked: the file is in an encrypted folder and no folder key was
	// given.
	ErrLocked = errors.New("coeditclient: the file is in an encrypted folder; its folder key is needed")
	// ErrNotEncrypted: a folder key was given and the server says the file is
	// not encrypted. ⚠ Going on would hand it the text in the clear.
	ErrNotEncrypted = errors.New("coeditclient: the server says this file is not encrypted; nothing was sent")
	// ErrWrongKey: the session's key does not open with the folder key.
	ErrWrongKey = errors.New("coeditclient: the session does not open with this folder key")
	// ErrNotText: the file is not UTF-8 text.
	ErrNotText = errors.New("coeditclient: the file is not UTF-8 text; it is not edited together from here")
	// ErrReadOnly: this member may read the file and not change it.
	ErrReadOnly = errors.New("coeditclient: you may read this file, not change it")
	// ErrLeft: the session was left.
	ErrLeft = errors.New("coeditclient: the session was left")
)

// EndedError says the server took this member out: "revoked" (no longer
// allowed), "rekeyed" (the folder has a new key: join again with it), "locked"
// (another program has the file), "timeout", "closed", "gone".
type EndedError struct{ Reason string }

func (e *EndedError) Error() string { return "the editing session ended for you: " + e.Reason }

// Options say which file to join.
type Options struct {
	Client *cliclient.Client
	// Path is the file, "docs://X/notes.md" (in a folder with encrypted names,
	// as the server stores it).
	Path string
	// FolderKey is the encrypted folder's key, PreviousKey the one before it
	// while the folder is changing keys; nil in an ordinary folder. Both are
	// copied, and Leave wipes the copies.
	FolderKey, PreviousKey []byte

	// retry is the shortest wait between two attempts (tests).
	retry time.Duration
}

// Member is one connection in a session.
type Member struct {
	Client string `json:"client"`
	// User is an opaque id of the person, in this session only.
	User    string `json:"user"`
	Name    string `json:"name"`
	CanEdit bool   `json:"can_edit"`
}

// Entry is something that happened in the session. Kind is "text", "join",
// "leave", "saved", or "rekey".
type Entry struct {
	Seq    uint64
	Kind   string
	Client string // whose
	At     time.Time
	// Op is what another member changed (text), as it is made in Text() as it
	// was before this entry. This member's own changes are not told again.
	Op textot.Op
	// Member is who came in (join).
	Member *Member
	// Through is the last entry the file holds now (saved).
	Through uint64
	// Until is when the membership ends, for a new folder key (rekey): save
	// before then.
	Until time.Time
}

// Saved is what a save did.
type Saved struct {
	// Path is where it went, Conflict the name of the copy beside the file when
	// somebody had changed that outside the session.
	Path     string `json:"path"`
	Conflict string `json:"conflict"`
	Size     int64  `json:"size"`
	// Through is the last entry of the log it holds.
	Through uint64 `json:"-"`
	// Later: the file already held a later save, which has this member's
	// changes in it; nothing was written.
	Later bool `json:"-"`
}

// Session is a membership in the editing of one text. Safe for concurrent use;
// Text, Entries and AppendText belong to one goroutine, which alone moves the
// text it sees.
type Session struct {
	o     Options
	sid   string
	token string
	me    Member
	keys  sessionKeys
	e2e   bool
	limit int64 // a socket frame

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	saving sync.Mutex

	mu    sync.Mutex
	texts texts
	log   *logReader
	in    []Member // the others, as the log has it
	ctr   uint64
	moved chan struct{} // closed and made again whenever something changed
	ready chan struct{}
	done  chan struct{}
	err   error
}

type joined struct {
	Session   string `json:"session"`
	Doc       string `json:"doc"`
	Created   bool   `json:"created"`
	Me        Member `json:"me"`
	Head      uint64 `json:"head"`
	KeyMode   string `json:"key_mode"`
	Key       []byte `json:"key"`
	SealedKey string `json:"sealed_key"`
	Token     string `json:"token"`
	Socket    struct {
		Ticket string `json:"ticket"`
	} `json:"socket"`
	Limits struct {
		MaxEntryBytes int64 `json:"max_entry_bytes"`
	} `json:"limits"`
}

// Join joins the session of a file, or starts it. Text answers the text as the
// session has it when Join returns. A refusal is a *cliclient.APIError with the
// server's code: coedit_locked when another program has the file open (its
// body's `holder` says who), coedit_nothing_to_watch when this member may only
// read and nobody is editing, coedit_not_text, coedit_too_large.
//
// ctx is the joining's; the session lasts until Leave.
func Join(ctx context.Context, o Options) (*Session, error) {
	if o.retry <= 0 {
		o.retry = time.Second
	}
	o.FolderKey, o.PreviousKey = bytes.Clone(o.FolderKey), bytes.Clone(o.PreviousKey)
	j, err := ask(ctx, o)
	if err != nil {
		wipe(o)
		return nil, err
	}
	s := &Session{
		o: o, sid: j.Session, token: j.Token, me: j.Me,
		// An entry travels as base64 inside JSON.
		limit: max(j.Limits.MaxEntryBytes, 1<<20)*4/3 + 64<<10,
		moved: make(chan struct{}), ready: make(chan struct{}, 1), done: make(chan struct{}),
	}
	s.ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	if err := s.open(ctx, j); err != nil {
		// Nobody else can join while the member that started it is in there
		// without a base.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = s.Leave(lctx)
		return nil, err
	}
	return s, nil
}

// ask joins, waiting for a session that is only just being made.
func ask(ctx context.Context, o Options) (joined, error) {
	for try := 1; ; try++ {
		var j joined
		raw, err := o.Client.CoEdit(ctx, http.MethodPost, "/join", nil,
			map[string]any{"path": o.Path, "e2e": o.FolderKey != nil}, maxAnswer)
		if err == nil {
			if err = json.Unmarshal(raw, &j); err == nil && (j.Session == "" || j.Me.Client == "" || j.Token == "") {
				err = errors.New("no session in it")
			}
			if err != nil {
				return j, fmt.Errorf("coeditclient: the server's answer: %w", err)
			}
			return j, nil
		}
		if code(err) != "coedit_not_ready" || try == 20 {
			return j, err
		}
		if !sleep(ctx, o.retry) {
			return j, ctx.Err()
		}
	}
}

func (s *Session) open(ctx context.Context, j joined) error {
	raw, err := s.sessionKey(ctx, j)
	if err != nil {
		return err
	}
	s.keys, err = deriveKeys(raw, s.sid)
	clear(raw)
	if err != nil {
		return err
	}
	base, err := s.base(ctx, j.Created)
	if err != nil {
		return err
	}
	if !utf8.Valid(base) {
		return ErrNotText
	}
	s.texts.log.text = string(base)
	s.texts.seen.text = string(base)
	s.log = newLogReader(s.keys.log, s.sid)
	s.wg.Add(2)
	go s.listen(j.Socket.Ticket)
	go s.send()
	if err := s.wait(ctx, func() bool { return s.log.head >= j.Head }); err != nil {
		return err
	}
	s.Entries()
	return nil
}

func (s *Session) sessionKey(ctx context.Context, j joined) ([]byte, error) {
	switch {
	case j.KeyMode == "server" && s.o.FolderKey != nil:
		return nil, ErrNotEncrypted
	case j.KeyMode == "server":
		return j.Key, nil
	case j.KeyMode != "folder" || j.Doc == "":
		return nil, fmt.Errorf("coeditclient: a session key this filex does not know (%q)", j.KeyMode)
	case s.o.FolderKey == nil:
		return nil, ErrLocked
	}
	s.e2e = true
	if !j.Created {
		raw, ok := unwrapKey([][]byte{s.o.FolderKey, s.o.PreviousKey}, j.SealedKey, s.sid, j.Doc)
		if !ok {
			return nil, ErrWrongKey
		}
		return raw, nil
	}
	raw := make([]byte, keyBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	sealed, err := wrapKey(s.o.FolderKey, raw, s.sid, j.Doc)
	if err == nil {
		_, err = s.call(ctx, "/key", map[string]any{"sealed": sealed})
	}
	return raw, err
}

// base is the text the log's changes are made in: the file as it is, stored
// for the others, for the member that starts the session.
func (s *Session) base(ctx context.Context, created bool) ([]byte, error) {
	at := "/" + s.sid + "/blob/" + baseBlob
	if !created {
		sealed, err := s.o.Client.CoEdit(ctx, http.MethodGet, at, s.caller(), nil, maxSealed)
		if err != nil {
			return nil, err
		}
		plain, ok := openBlob(s.keys.blob, s.sid, baseBlob, sealed)
		if !ok {
			return nil, &LogError{Problem: Forged}
		}
		return plain, nil
	}
	plain, err := s.o.Client.ReadSmall(ctx, s.o.Path, maxStored)
	if err != nil {
		return nil, err
	}
	if s.e2e {
		var out bytes.Buffer
		if err := e2edecrypt.DecryptFileStream(&out, bytes.NewReader(plain), s.o.FolderKey, s.o.PreviousKey); err != nil {
			return nil, err
		}
		plain = out.Bytes()
	}
	if !utf8.Valid(plain) {
		return nil, ErrNotText
	}
	sealed, err := sealBlob(s.keys.blob, s.sid, baseBlob, plain)
	if err != nil {
		return nil, err
	}
	_, err = s.o.Client.CoEdit(ctx, http.MethodPut, at, s.caller(), sealed, maxAnswer)
	return plain, err
}

// Me is this member, as the server knows it.
func (s *Session) Me() Member { return s.me }

// Text is the text as this caller sees it: with its own changes, and the
// others' as far as Entries handed them over.
func (s *Session) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.texts.seen.String()
}

// Members are the others that are in the session, by the log as far as it was
// read, in the order they came.
func (s *Session) Members() []Member {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.in)
}

// Ready is signalled when Entries has something.
func (s *Session) Ready() <-chan struct{} { return s.ready }

// Entries hands over what happened since the last call, in the log's order, and
// moves Text past it.
func (s *Session) Entries() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.texts.see()
}

// Done is closed when the session is over for this member; Err says why. What
// was not saved by then is still in Text.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err is why the session is over: *LogError, *EndedError, *cliclient.APIError
// (the relay refused a change: code coedit_log_full asks for a save and a new
// session), or ErrLeft. nil while it goes on.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// AppendText makes a change in Text and sends it to the others. It returns at
// once: a connection that is away gets it when it is back. A change made
// against another text is refused (textot.ErrLength).
func (s *Session) AppendText(op textot.Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.err != nil:
		return s.err
	case !s.me.CanEdit:
		return ErrReadOnly
	}
	if err := s.texts.local(op); err != nil {
		return err
	}
	s.changed()
	return nil
}

// Save writes the text over the session's file, once every change made here is
// in the log: what is saved is the text everybody has. In an encrypted folder it
// is sealed with the folder key, and a file changed outside the session refuses
// it (code `changed`); elsewhere such a save goes to a copy beside the file
// (Saved.Conflict).
func (s *Session) Save(ctx context.Context) (Saved, error) {
	s.saving.Lock()
	defer s.saving.Unlock()
	if !s.me.CanEdit {
		return Saved{}, ErrReadOnly
	}
	var (
		text string
		out  Saved
	)
	if err := s.wait(ctx, func() bool {
		if !s.texts.allLanded() {
			return false
		}
		text, out.Through = s.texts.log.String(), s.log.head
		return true
	}); err != nil {
		return Saved{}, err
	}
	q := s.caller()
	q.Set("through", strconv.FormatUint(out.Through, 10))
	body := []byte(text)
	if s.e2e {
		q.Set("e2e", "1")
		var err error
		if body, err = e2edecrypt.EncryptContent(s.o.FolderKey, body, rand.Reader); err != nil {
			return Saved{}, err
		}
	}
	raw, err := s.o.Client.CoEdit(ctx, http.MethodPut, "/"+s.sid+"/save", q, body, maxAnswer)
	if code(err) == "coedit_save_order" {
		out.Later = true
		return out, nil
	}
	if err != nil {
		return Saved{}, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Saved{}, fmt.Errorf("coeditclient: the server's answer: %w", err)
	}
	return out, nil
}

// Leave takes this member out; also to be called once Done is closed. Changes
// that were not sent or saved are lost to the others: Save first.
func (s *Session) Leave(ctx context.Context) error {
	var ended *EndedError
	over := errors.As(s.Err(), &ended) || errors.Is(s.Err(), ErrLeft)
	s.fail(ErrLeft)
	s.wg.Wait()
	s.saving.Lock()
	defer s.saving.Unlock()
	wipe(s.o)
	if over {
		return nil
	}
	_, err := s.call(ctx, "/leave", nil)
	if code(err) == "coedit_gone" {
		return nil
	}
	return err
}

func wipe(o Options) {
	clear(o.FolderKey)
	clear(o.PreviousKey)
}

// ---------------------------------------------------------------------------

func (s *Session) caller() url.Values {
	return url.Values{"client": {s.me.Client}, "token": {s.token}}
}

// call makes a member's JSON request.
func (s *Session) call(ctx context.Context, p string, more map[string]any) ([]byte, error) {
	body := map[string]any{"client": s.me.Client, "token": s.token}
	for k, v := range more {
		body[k] = v
	}
	return s.o.Client.CoEdit(ctx, http.MethodPost, "/"+s.sid+p, nil, body, maxAnswer)
}

func code(err error) string {
	var ae *cliclient.APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

// passes reports whether a failed request may do better later: no answer, a
// busy server, too many requests.
func passes(err error) bool {
	var ae *cliclient.APIError
	return !errors.As(err, &ae) || ae.Status >= 500 || ae.Status == http.StatusTooManyRequests
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// pause is the wait before attempt n+1: it doubles, up to 32 times the first.
func (s *Session) pause(n int) bool { return sleep(s.ctx, s.o.retry<<min(n, 5)) }

// changed wakes whoever waits. Caller holds s.mu.
func (s *Session) changed() {
	close(s.moved)
	s.moved = make(chan struct{})
}

// fail ends the session, for the first reason given.
func (s *Session) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return
	}
	s.err = err
	close(s.done)
	s.changed()
	s.cancel()
}

// wait waits until ok, asked with s.mu held, is true.
func (s *Session) wait(ctx context.Context, ok func() bool) error {
	for {
		s.mu.Lock()
		if s.err != nil {
			defer s.mu.Unlock()
			return s.err
		}
		if ok() {
			s.mu.Unlock()
			return nil
		}
		moved := s.moved
		s.mu.Unlock()
		select {
		case <-moved:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// send places this member's changes in the log, one at a time: sealed for the
// place after the last entry read, and sealed again, moved past what came in
// between, when somebody else got that place.
func (s *Session) send() {
	defer s.wg.Done()
	for try := 0; ; {
		var (
			ct   []byte
			base uint64
			ctr  uint64
			err  error
		)
		if s.wait(s.ctx, func() bool {
			op := s.texts.toSend()
			if op == nil {
				return false
			}
			s.ctr++
			base, ctr = s.log.head, s.ctr
			ct, err = sealEntry(s.keys.log, header{sid: s.sid, seq: base + 1, client: s.me.Client, ctr: ctr, kind: kindText}, s.log.last, op)
			return true
		}) != nil {
			return
		}
		if err != nil {
			s.fail(err)
			return
		}
		raw, err := s.call(s.ctx, "/append", map[string]any{"kind": kindText, "base": base, "ctr": ctr, "ct": ct})
		var at struct{ Seq, Head uint64 }
		var ae *cliclient.APIError
		switch {
		case err == nil:
			if json.Unmarshal(raw, &at) != nil || at.Seq != base+1 {
				s.fail(&LogError{Seq: at.Seq, Problem: Gap})
				return
			}
		case code(err) == "coedit_conflict" && errors.As(err, &ae) && json.Unmarshal(ae.Body, &at) == nil && at.Head > base:
			at.Seq = at.Head
		case s.ctx.Err() != nil:
			return
		case passes(err):
			// It may have been placed and the answer lost: then the next
			// attempt is refused its place, and the log shows the change.
			if try++; !s.pause(try) {
				return
			}
			continue
		case code(err) == "coedit_gone":
			// The socket says why.
			if try++; !s.pause(try) {
				return
			}
			if try > 5 {
				s.fail(&EndedError{Reason: "gone"})
			}
			continue
		default:
			s.fail(err)
			return
		}
		try = 0
		if s.wait(s.ctx, func() bool { return s.log.head >= at.Seq }) != nil {
			return
		}
	}
}

// listen keeps a socket open and reads the log from it.
func (s *Session) listen(ticket string) {
	defer s.wg.Done()
	for try := 0; ; {
		if ticket != "" {
			if s.read(ticket) {
				try = 0
			}
		}
		if s.ctx.Err() != nil {
			return
		}
		if try++; !s.pause(try - 1) {
			return
		}
		ticket = ""
		raw, err := s.call(s.ctx, "/ticket", nil)
		var t struct{ Ticket string }
		switch {
		case err == nil && json.Unmarshal(raw, &t) == nil:
			ticket = t.Ticket
		case err != nil && code(err) == "coedit_gone":
			s.fail(&EndedError{Reason: "gone"})
			return
		case err != nil && !passes(err) && s.ctx.Err() == nil:
			s.fail(err)
			return
		}
	}
}

const pingEvery = 15 * time.Second

// read is one socket's life; it reports whether anything came over it.
func (s *Session) read(ticket string) (heard bool) {
	dctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
	conn, err := s.o.Client.DialCoEdit(dctx, ticket, s.limit)
	cancel()
	if err != nil {
		return false
	}
	defer conn.CloseNow()
	ctx, stop := context.WithCancel(s.ctx)
	defer stop()
	s.mu.Lock()
	from := s.log.head
	s.mu.Unlock()
	sub, _ := json.Marshal(map[string]any{"type": "subscribe", "from": from})
	if conn.Write(ctx, websocket.MessageText, sub) != nil {
		return false
	}
	// A connection that went quiet is given up, and the server hears that this
	// member is still there.
	go func() {
		defer stop()
		for sleep(ctx, pingEvery) {
			pctx, done := context.WithTimeout(ctx, pingEvery)
			err := conn.Ping(pctx)
			if err == nil {
				err = conn.Write(pctx, websocket.MessageText, []byte(`{"type":"ping"}`))
			}
			done()
			if err != nil {
				return
			}
		}
	}()
	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return heard
		}
		heard = true
		var f struct {
			Type    string
			Entry   wireEntry
			Reason  string
			UntilMs int64 `json:"until_ms"`
		}
		if json.Unmarshal(raw, &f) != nil {
			continue
		}
		switch f.Type {
		case "entry":
			if err := s.take(f.Entry); err != nil {
				s.fail(err)
				return heard
			}
		case "rekey":
			s.mu.Lock()
			s.tell(Entry{Kind: "rekey", Until: time.UnixMilli(f.UntilMs)})
			s.mu.Unlock()
		case "error":
			// The log is shorter than what was read of it.
			s.fail(&LogError{Seq: from, Problem: Gap})
			return heard
		case "ended":
			s.fail(&EndedError{Reason: f.Reason})
			return heard
		}
	}
}

// tell queues an entry that changes no text. Caller holds s.mu.
func (s *Session) tell(e Entry) {
	s.texts.unseen = append(s.texts.unseen, e)
	s.wake()
}

func (s *Session) wake() {
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

// take reads the next entry of the log.
func (s *Session) take(w wireEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	body, err := s.log.read(w)
	if err != nil {
		return err
	}
	defer s.changed()
	e := Entry{Seq: w.Seq, Kind: w.Kind, Client: w.Client, At: time.UnixMilli(w.At), Member: w.Member, Through: w.Through}
	if w.Kind != kindText {
		switch out := func(m Member) bool { return m.Client == w.Client }; {
		case w.Kind == "join" && w.Member != nil && w.Client != s.me.Client:
			s.in = append(slices.DeleteFunc(s.in, out), *w.Member)
		case w.Kind == "leave":
			s.in = slices.DeleteFunc(s.in, out)
		}
		s.tell(e)
		return nil
	}
	if e.Op, err = textot.Parse(body); err == nil {
		if w.Client == s.me.Client {
			err = s.texts.landed(e.Op)
		} else if err = s.texts.remote(e); err == nil {
			s.wake()
		}
	}
	if err != nil {
		s.log.failed = &LogError{Seq: w.Seq, Problem: Unfit}
		return s.log.failed
	}
	return nil
}

// TextApp is the Status.App of a text, edited here or in the web app's own
// editor (internal/coedit's).
const TextApp = "filex-text"

// Status is who is editing a file together, with whatever app.
type Status struct {
	Active bool   `json:"active"`
	App    string `json:"app"`
	// Members are the people, one each however many windows they have open;
	// Client is empty.
	Members []Member `json:"members"`
	// Unsaved without Active: the members left before their work was saved,
	// and whoever joins next finds it.
	Unsaved bool   `json:"unsaved"`
	SavedAt int64  `json:"saved_at"` // Unix milliseconds, 0 for never
	SavedBy string `json:"saved_by"`
}

// StatusOf asks who is editing a file, without joining.
func StatusOf(ctx context.Context, c *cliclient.Client, path string) (Status, error) {
	var out Status
	raw, err := c.CoEdit(ctx, http.MethodGet, "/status", url.Values{"path": {path}}, nil, maxAnswer)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}
