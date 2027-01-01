package ftp

// Who has the session while a download is open (task #685).
//
// An FTP session moves one file at a time, so a download has its session to
// itself until it is closed. It used to keep the driver's lock that long too,
// and whoever read one file to write another - a WebDAV COPY, a transfer
// inside the storage - waited for itself, forever, with every other operation
// on the storage behind it.
//
// Now the download takes the session along and frees the lock. What comes
// meanwhile dials a session, which the storage keeps; a download that ends
// gives its own back when the storage has none. So there is a second
// connection only while two things really happen at once.
//
// ⚠ A server may allow no second connection (421, 530, or it hangs up). Then
// the operation waits for a download to end, as before, but no longer than
// lentWait: it may be waiting for its own caller.

import (
	"context"
	"errors"
	"io"
	"net/textproto"
	"sync"
	"time"

	goftp "github.com/jlaffaye/ftp"

	"github.com/brf-tech/filex/backend/internal/storage/stall"
)

// maxDownloads is how many downloads have a session at a time; a further one
// waits. Servers bound the connections of one account or address, often at 5
// to 10.
const maxDownloads = 4

// lentWait is how long an operation the server had no connection for waits for
// a download to end. A variable for the tests.
var lentWait = time.Minute

// lending counts the sessions open downloads have.
type lending struct {
	once  sync.Once
	slots chan struct{}

	mu   sync.Mutex
	n    int
	back chan struct{} // closed when the next download ends
}

func (l *lending) take(ctx context.Context) error {
	l.once.Do(func() { l.slots = make(chan struct{}, maxDownloads) })
	select {
	case l.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *lending) free() { <-l.slots }

func (l *lending) out() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n++; l.back == nil {
		l.back = make(chan struct{})
	}
}

func (l *lending) in() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n--
	close(l.back)
	l.back = nil
	if l.n > 0 {
		l.back = make(chan struct{})
	}
}

// nextReturn is closed when the next of the downloads open now ends; nil when
// there is none. Asked before an attempt, so that one that ends during it
// counts.
func (l *lending) nextReturn() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.back
}

func (l *lending) waitReturn(ctx context.Context, back <-chan struct{}) bool {
	if back == nil {
		return false
	}
	t := time.NewTimer(lentWait)
	defer t.Stop()
	select {
	case <-back:
		return true
	case <-t.C:
	case <-ctx.Done():
	}
	return false
}

// turnedAway: the server answered a new connection with a refusal, or hung up
// on it. One that could not be reached is not that.
func turnedAway(err error) bool {
	var ce *connectError
	if !errors.As(err, &ce) {
		return false
	}
	var pe *textproto.Error
	return errors.As(err, &pe) || errors.Is(err, io.EOF)
}

// download is an open RETR with the session it runs on.
type download struct {
	r    io.ReadCloser
	d    *Driver
	conn *goftp.ServerConn
	ctrl *stall.Conn
	once sync.Once
	err  error
}

func (dl *download) Read(p []byte) (int, error) { return dl.r.Read(p) }

func (dl *download) Close() error {
	dl.once.Do(func() {
		dl.err = dl.r.Close()
		// Closing before the server finished sending (a bounded range read, or
		// a client that hung up) leaves the transfer-complete reply unread on
		// the control channel, and the next command would read it as its own
		// answer: that session ends here.
		if dl.err != nil || !dl.d.giveBack(dl.conn, dl.ctrl) {
			_ = dl.conn.Quit()
		}
		dl.d.lent.in()
		dl.d.lent.free()
	})
	return dl.err
}

// giveBack makes c the storage's session again, unless it has one, or somebody
// is about to dial it.
func (d *Driver) giveBack(c *goftp.ServerConn, ctrl *stall.Conn) bool {
	select {
	case d.sem <- struct{}{}:
	default:
		return false
	}
	defer d.unlock()
	if d.conn != nil || d.closed {
		return false
	}
	d.conn, d.ctrl = c, ctrl
	return true
}

// retr opens a download, which leaves with the session.
func (d *Driver) retr(ctx context.Context, p string, off uint64) (io.ReadCloser, error) {
	if err := d.lent.take(ctx); err != nil {
		return nil, err
	}
	var dl *download
	err := d.run(ctx, true, func(c *goftp.ServerConn) error {
		resp, err := c.RetrFrom(d.join(p), off)
		if err != nil {
			return err
		}
		dl = &download{r: resp, d: d, conn: d.conn, ctrl: d.ctrl}
		d.conn, d.ctrl = nil, nil
		d.lent.out()
		return nil
	})
	if err != nil {
		d.lent.free()
		return nil, err
	}
	return dl, nil
}
