package mountctl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
)

const (
	lineMax    = 64 << 10 // of a request
	backlogMax = 100
	// queueMax is how far a reader may fall behind before it is cut off.
	queueMax    = 256
	writeWithin = 10 * time.Second
	closeWithin = 5 * time.Second
)

// Server is the channel's end in `filex mount`. It takes notices from the
// start, and questions from Serve on.
type Server struct {
	drive *Drive
	ln    net.Listener
	addr  string

	ctx    context.Context // until Close
	cancel context.CancelFunc
	asked  sync.WaitGroup // questions being answered
	conns  sync.WaitGroup

	mu      sync.Mutex
	links   map[*link]bool // true: it watches
	unseen  []Event        // the notices nobody has watched yet
	closing bool
	// going is the last EventUploads whoever watches was sent.
	going []mountfs.Upload
}

// NewServer is one that nobody can reach yet.
func NewServer() *Server {
	s := &Server{links: map[*link]bool{}}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

// Serve opens the channel of d and answers its address.
func (s *Server) Serve(d *Drive) (addr string, err error) {
	ln, addr, err := listen()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.drive, s.ln, s.addr = d, ln, addr
	for i := range s.unseen {
		s.unseen[i].File = d.file(s.unseen[i].Path)
	}
	s.mu.Unlock()
	s.conns.Go(s.follow)
	go func() {
		for {
			c, err := ln.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
				continue
			}
			s.take(c)
		}
	}()
	return addr, nil
}

// Close ends every connection, once what was asked is answered.
func (s *Server) Close() {
	s.mu.Lock()
	s.closing = true
	ln := s.ln
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	answered := make(chan struct{})
	go func() { s.asked.Wait(); close(answered) }()
	select {
	case <-answered:
	case <-time.After(closeWithin):
	}
	s.cancel()
	s.mu.Lock()
	for l := range s.links {
		l.end()
	}
	s.mu.Unlock()
	s.conns.Wait()
}

// Notice tells whoever watches. When nobody does, it is kept for the next one.
func (s *Server) Notice(n mountfs.Notice) {
	e := Event{Event: EventNotice, At: time.Now(), Kind: n.Kind, Path: n.Path, Folder: n.Folder,
		Person: n.Person, Actions: n.Actions, Text: n.Text}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drive != nil {
		e.File = s.drive.file(e.Path)
	}
	if !s.tell(e) {
		if len(s.unseen) >= backlogMax {
			s.unseen = slices.Delete(s.unseen, 0, 1)
		}
		s.unseen = append(s.unseen, e)
	}
	if n.Folder != "" {
		s.tell(Event{Event: EventChanged})
	}
}

// Watched reports whether a program is there to show what Notice tells.
func (s *Server) Watched() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for l, watches := range s.links {
		select {
		case <-l.over:
		default:
			if watches {
				return true
			}
		}
	}
	return false
}

// Changed says that the status is another one now.
func (s *Server) Changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tell(Event{Event: EventChanged})
}

// uploadsEvery is how often whoever watches hears how far the uploads are.
const uploadsEvery = time.Second

// uploadsMax bounds one event: a folder of thousands that is copied in is told
// every second.
const uploadsMax = 50

// follow tells whoever watches of the uploads.
func (s *Server) follow() {
	tick := time.NewTicker(uploadsEvery)
	defer tick.Stop()
	ended := s.drive.FS.Ended()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		if !s.Watched() {
			continue
		}
		now := s.drive.FS.Uploads()
		s.mu.Lock()
		if !slices.Equal(now, s.going) {
			s.going = now
			s.tell(Event{Event: EventUploads, Uploads: now[:min(len(now), uploadsMax)], Count: len(now), Pending: pending(now)})
		}
		// ⚠ A small file is there and gone between two looks, and no event says
		// that OpTransfers has something new.
		if n := s.drive.FS.Ended(); n != ended {
			ended = n
			s.tell(Event{Event: EventChanged})
		}
		s.mu.Unlock()
	}
}

// tell reports whether anybody watches. The caller holds mu.
func (s *Server) tell(e Event) (any bool) {
	for l, watches := range s.links {
		if watches && l.send(e) {
			any = true
		}
	}
	return any
}

// ─────────────────────────── one connection ───────────────────────────

type link struct {
	c    net.Conn
	out  chan []byte
	over chan struct{}
	once sync.Once
}

func (l *link) end() { l.once.Do(func() { close(l.over) }) }

// send queues v. A reader that does not read is cut off.
func (l *link) send(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	select {
	case <-l.over:
		return false
	default:
	}
	select {
	case l.out <- append(b, '\n'):
		return true
	default:
		l.end()
		return false
	}
}

func (s *Server) take(c net.Conn) {
	l := &link{c: c, out: make(chan []byte, queueMax), over: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		_ = c.Close()
		return
	}
	s.links[l] = false
	s.conns.Go(func() { l.write() })
	s.conns.Go(func() {
		s.read(l)
		l.end()
		s.mu.Lock()
		delete(s.links, l)
		s.mu.Unlock()
	})
}

// write sends what is queued, and hangs up when the link is over.
func (l *link) write() {
	defer func() { _ = l.c.Close() }()
	put := func(b []byte) bool {
		_ = l.c.SetWriteDeadline(time.Now().Add(writeWithin))
		_, err := l.c.Write(b)
		return err == nil
	}
	for {
		select {
		case b := <-l.out:
			if !put(b) {
				l.end()
				return
			}
		case <-l.over:
			for {
				select {
				case b := <-l.out:
					if !put(b) {
						return
					}
				default:
					return
				}
			}
		}
	}
}

func (s *Server) read(l *link) {
	lines := bufio.NewScanner(l.c)
	lines.Buffer(make([]byte, 0, 4096), lineMax)
	for lines.Scan() {
		if len(strings.TrimSpace(lines.Text())) == 0 {
			continue
		}
		var q Request
		if err := json.Unmarshal(lines.Bytes(), &q); err != nil {
			// ⚠ Not the error: it can repeat a piece of the line.
			l.send(answer{ID: q.ID, Error: &Error{Code: CodeUnknown, Message: "this is no request of the filex mount channel"}})
			return
		}
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return
		}
		s.asked.Add(1)
		s.mu.Unlock()
		if q.Op == OpWatch {
			s.watch(l, q.ID)
			s.asked.Done()
			continue
		}
		go func() {
			defer s.asked.Done()
			a := answer{ID: q.ID, OK: true}
			res, err := s.do(q)
			if err != nil {
				a.OK, a.Error = false, Refusal(err)
			} else {
				a.Result = res
			}
			l.send(a)
			if q.Op == OpUnlock || q.Op == OpLock || (q.Op == OpRecover && err == nil) {
				s.Changed()
			}
		}()
	}
}

func (s *Server) watch(l *link, id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l.send(answer{ID: id, OK: true})
	for _, e := range s.unseen {
		l.send(e)
	}
	s.unseen, s.going = nil, nil
	if _, there := s.links[l]; there {
		s.links[l] = true
	}
}

// do answers one question. It goes on when whoever asked hangs up: a folder is
// not left half unlocked.
func (s *Server) do(q Request) (any, error) {
	d := s.drive
	switch q.Op {
	case OpStatus:
		st := d.status()
		st.Control = s.addr
		return st, nil
	case OpUnlock:
		return d.unlock(s.ctx, q.Folder, mountunlock.Secret{Password: q.Password, RecoveryKey: q.RecoveryKey})
	case OpLock:
		return d.lock(s.ctx, q.Folder)
	case OpResolve:
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		return d.resolve(ctx, q.Path)
	case OpLeft:
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Minute)
		defer cancel()
		return d.FS.Left(ctx, q.Check), nil
	case OpRecover:
		return d.FS.Recover(s.ctx, mountfs.Recovery{ID: q.Item, Action: q.Action, To: q.To, Readable: q.Readable,
			Password: q.Password, RecoveryKey: q.RecoveryKey})
	case OpTransfers:
		return d.FS.Transfers(), nil
	case OpUnmount:
		return nil, d.unmount(q.Force)
	}
	return nil, &Error{Code: CodeUnknown, Message: "this filex does not know the request " + strings.ToValidUTF8(q.Op[:min(len(q.Op), 40)], "")}
}
