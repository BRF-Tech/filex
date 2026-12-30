package mountctl

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/mountfs"
)

// ErrGone is a question to a mount that has ended.
var ErrGone = errors.New("this filex mount has ended")

const dialWithin = 3 * time.Second

// Client is one connection to a mounted drive.
type Client struct {
	c      net.Conn
	events chan Event

	mu     sync.Mutex
	last   int64
	waits  map[int64]chan result
	closed bool
}

type result struct {
	ID     int64           `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error
	Event string `json:"event"`
}

// Dial connects to the channel at addr, and refuses one that is another
// user's: a password goes through it.
func Dial(ctx context.Context, addr string) (*Client, error) {
	ctx, cancel := context.WithTimeout(ctx, dialWithin)
	defer cancel()
	c, err := dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	cl := &Client{c: c, waits: map[int64]chan result{}, events: make(chan Event, queueMax)}
	go cl.read()
	return cl, nil
}

// Close hangs up. The drive stays.
func (c *Client) Close() { _ = c.c.Close() }

// Events are what comes after Watch. It is closed when the mount ends.
func (c *Client) Events() <-chan Event { return c.events }

func (c *Client) read() {
	r := bufio.NewReader(c.c)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		var a result
		if json.Unmarshal(line, &a) != nil {
			continue
		}
		if a.Event != "" {
			var e Event
			if json.Unmarshal(line, &e) == nil {
				select {
				case c.events <- e:
				default: // nobody reads them
				}
			}
			continue
		}
		c.mu.Lock()
		w := c.waits[a.ID]
		delete(c.waits, a.ID)
		c.mu.Unlock()
		if w != nil {
			w <- a
		}
	}
	_ = c.c.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for id, w := range c.waits {
		close(w)
		delete(c.waits, id)
	}
	close(c.events)
}

// ask puts q and reads its result into out, unless that is nil. A refusal is
// an *Error.
func (c *Client) ask(ctx context.Context, q Request, out any) error {
	w := make(chan result, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrGone
	}
	c.last++
	q.ID = c.last
	c.waits[q.ID] = w
	line, err := json.Marshal(q)
	if err == nil {
		_ = c.c.SetWriteDeadline(time.Now().Add(writeWithin))
		_, err = c.c.Write(append(line, '\n'))
	}
	c.mu.Unlock()
	if err != nil {
		return ErrGone
	}
	select {
	case a, ok := <-w:
		switch {
		case !ok:
			return ErrGone
		case !a.OK:
			e := a.Error
			return &e
		case out == nil:
			return nil
		}
		return json.Unmarshal(a.Result, out)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) Status(ctx context.Context) (s Status, err error) {
	err = c.ask(ctx, Request{Op: OpStatus}, &s)
	return s, err
}

// Unlock opens an encrypted folder, with its password or its recovery key.
func (c *Client) Unlock(ctx context.Context, folder, password, recoveryKey string) (u Unlocked, err error) {
	err = c.ask(ctx, Request{Op: OpUnlock, Folder: folder, Password: password, RecoveryKey: recoveryKey}, &u)
	return u, err
}

// Lock saves what was written in the folder and forgets its key.
func (c *Client) Lock(ctx context.Context, folder string) (u Unlocked, err error) {
	err = c.ask(ctx, Request{Op: OpLock, Folder: folder}, &u)
	return u, err
}

// Resolve says what a file of the drive is on the server.
func (c *Client) Resolve(ctx context.Context, file string) (p Place, err error) {
	err = c.ask(ctx, Request{Op: OpResolve, Path: file}, &p)
	return p, err
}

// Left are the files that are on this computer and not on the server.
func (c *Client) Left(ctx context.Context, check bool) (l []mountfs.LeftFile, err error) {
	err = c.ask(ctx, Request{Op: OpLeft, Check: check}, &l)
	return l, err
}

// Recover does what the person chose for one of them.
func (c *Client) Recover(ctx context.Context, r mountfs.Recovery) (done mountfs.Recovered, err error) {
	err = c.ask(ctx, Request{Op: OpRecover, Item: r.ID, Action: r.Action, To: r.To, Readable: r.Readable,
		Password: r.Password, RecoveryKey: r.RecoveryKey}, &done)
	return done, err
}

// Transfers are the latest uploads that are over, the newest first.
func (c *Client) Transfers(ctx context.Context) (t []mountfs.Transfer, err error) {
	err = c.ask(ctx, Request{Op: OpTransfers}, &t)
	return t, err
}

// Unmount detaches the drive, once everything is saved.
func (c *Client) Unmount(ctx context.Context, force bool) error {
	return c.ask(ctx, Request{Op: OpUnmount, Force: force}, nil)
}

// Watch has the notices sent to Events, first those nobody has seen.
func (c *Client) Watch(ctx context.Context) error {
	return c.ask(ctx, Request{Op: OpWatch}, nil)
}

// ─────────────────────────── all the drives ───────────────────────────

// Mounted is a drive of this user on this computer.
type Mounted struct {
	*Client
	Status Status // when it was found
}

// Drives are the drives of this user on this computer, by place. Whoever calls
// closes them.
func Drives(ctx context.Context) ([]Mounted, error) {
	addrs, err := addresses()
	if err != nil {
		return nil, err
	}
	found := make([]*Mounted, len(addrs))
	var wg sync.WaitGroup
	for i, addr := range addrs {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 2*dialWithin)
			defer cancel()
			c, err := Dial(ctx, addr)
			if err != nil {
				return
			}
			st, err := c.Status(ctx)
			if err != nil {
				c.Close()
				return
			}
			found[i] = &Mounted{c, st}
		})
	}
	wg.Wait()
	var out []Mounted
	for _, m := range found {
		if m != nil {
			out = append(out, *m)
		}
	}
	slices.SortFunc(out, func(a, b Mounted) int { return strings.Compare(a.Status.Where, b.Status.Where) })
	return out, nil
}

// On reports whether file is the drive's place, or lies on it.
func (s Status) On(file string) bool {
	_, ok := within(s.Path, file, runtime.GOOS)
	return ok || (s.Where != "" && same(strings.TrimRight(file, `/\`), strings.TrimRight(s.Where, `/\`), runtime.GOOS))
}
