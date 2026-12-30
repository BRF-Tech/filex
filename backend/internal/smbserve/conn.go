package smbserve

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// errDrop ends the connection without a reply. It is used whenever the peer
// broke the protocol in a way that a status code would only encourage.
var errDrop = errors.New("smbserve: dropping connection")

// conn is one TCP connection. A reader goroutine takes frames off the socket
// and hands requests to worker goroutines; one writer goroutine owns the
// socket for output, so responses of different requests never interleave.
type conn struct {
	srv   *Server
	nc    net.Conn
	since time.Time
	known atomic.Bool // Somebody has logged in on it
	// leaving: another stranger took its place. Under srv.mu.
	leaving bool

	sendq chan []byte
	done  chan struct{}
	once  sync.Once
	work  chan struct{} // Bounds the requests running at once
	slow  chan struct{} // Bounds the ones that were told to wait
	wg    sync.WaitGroup

	mu         sync.Mutex
	negotiated bool
	signAlgo   uint16
	preauth    [64]byte
	clientGUID [16]byte
	window     creditWindow
	sessions   map[uint64]*session
	failed     int // Logins

	pendMu       sync.Mutex
	pending      map[uint64]*asyncOp // By async id
	pendingByMsg map[uint64]*asyncOp
	earlyCancels map[uint64]struct{}
	nextAsync    atomic.Uint64
}

func newConn(s *Server, nc net.Conn) *conn {
	return &conn{
		srv:          s,
		nc:           nc,
		since:        time.Now(),
		sendq:        make(chan []byte, 16),
		done:         make(chan struct{}),
		work:         make(chan struct{}, maxInFlight),
		slow:         make(chan struct{}, maxSlow),
		window:       creditWindow{high: 1, used: map[uint64]struct{}{}},
		sessions:     map[uint64]*session{},
		pending:      map[uint64]*asyncOp{},
		pendingByMsg: map[uint64]*asyncOp{},
		earlyCancels: map[uint64]struct{}{},
	}
}

// creditWindow is the set of message ids the client may use next. Every id
// can be used once, so a captured request cannot be replayed on the connection.
type creditWindow struct {
	low, high uint64
	used      map[uint64]struct{}
}

func (w *creditWindow) consume(mid uint64, charge uint16) bool {
	n := uint64(max(charge, 1))
	if mid < w.low || mid+n < mid || mid+n > w.high {
		return false
	}
	for i := uint64(0); i < n; i++ {
		if _, dup := w.used[mid+i]; dup {
			return false
		}
	}
	for i := uint64(0); i < n; i++ {
		w.used[mid+i] = struct{}{}
	}
	for {
		if _, ok := w.used[w.low]; !ok {
			return true
		}
		delete(w.used, w.low)
		w.low++
	}
}

// grant hands out credits for one response. What the request spent comes back,
// plus what it asked for beyond one, in the same steps Samba and Windows use.
// This is how a client's balance grows: a client that only ever got back what
// it spent could never have more than one large read on the wire at a time.
func (w *creditWindow) grant(requested, charge uint16, loggedIn bool) uint16 {
	extra := uint64(max(requested, 1) - 1)
	limit := uint64(maxExtraCredits)
	if loggedIn {
		// A finished login may take its whole request at once
		limit = maxCredits
	}
	want := uint64(max(charge, 1)) + min(extra, limit)

	outstanding := w.high - w.low - uint64(len(w.used))
	room := uint64(0)
	if outstanding < maxCredits {
		room = maxCredits - outstanding
	}
	want = min(want, room)
	if want == 0 && outstanding == 0 {
		want = 1
	}
	w.high += want
	return uint16(want)
}

// part is one request of a compound.
type part struct {
	hdr wire.Header
	raw []byte // From this header to the next one, as the signature covers it
}

// splitCompound cuts a frame into its requests.
func splitCompound(frame []byte) ([]*part, error) {
	out := []*part{}
	for off := 0; ; {
		h, err := wire.ParseHeader(frame[off:])
		if err != nil {
			return nil, err
		}
		end := len(frame)
		if h.NextCommand != 0 {
			if h.NextCommand%8 != 0 || h.NextCommand < wire.HeaderSize || uint64(h.NextCommand) > uint64(len(frame)-off) {
				return nil, wire.ErrMalformed
			}
			end = off + int(h.NextCommand)
		}
		out = append(out, &part{hdr: h, raw: frame[off:end]})
		if h.NextCommand == 0 {
			return out, nil
		}
		if len(out) >= maxCompound {
			return nil, wire.ErrMalformed
		}
		off = end
	}
}

// serve runs the connection until it ends.
func (c *conn) serve() {
	go c.writeLoop()
	c.guard(func() { _ = c.readLoop() })
	c.shutdown()
	c.wg.Wait()
	c.closeAll()
}

// guard runs f. ⚠ Without it one request the server has a bug for would end the
// whole process, and with it every other drive and every file not uploaded yet.
// Such a request ends its connection instead; the client connects again.
func (c *conn) guard(f func()) (ok bool) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		ok = false
		// Where, and not what: the message can hold a piece of a file.
		c.srv.log("A request could not be handled, closing the connection (" + panicSite() + ")")
		c.shutdown()
	}()
	f()
	return true
}

// panicSite is the file and line of this package that panicked.
func panicSite() string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	for {
		f, more := frames.Next()
		if strings.Contains(f.File, "smbserve") && !strings.HasSuffix(f.Function, "guard.func1") {
			return f.File[strings.LastIndexByte(f.File, '/')+1:] + ":" + strconv.Itoa(f.Line)
		}
		if !more {
			return "outside smbserve"
		}
	}
}

func (c *conn) shutdown() {
	c.once.Do(func() {
		close(c.done)
		_ = c.nc.Close()
	})
}

func (c *conn) writeLoop() {
	for {
		select {
		case frame := <-c.sendq:
			_ = c.nc.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := c.nc.Write(frame); err != nil {
				c.shutdown()
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *conn) readLoop() error {
	// ⚠ For the whole login, not for each message of it.
	_ = c.nc.SetReadDeadline(time.Now().Add(c.srv.cfg.LoginTimeout))
	head := make([]byte, 4)
	for {
		if _, err := io.ReadFull(c.nc, head); err != nil {
			return err
		}
		size := int(head[1])<<16 | int(head[2])<<8 | int(head[3])
		limit := maxPreloginSize
		if c.known.Load() {
			limit = maxFrameSize
		}
		if head[0] != 0 || size < wire.HeaderSize || size > limit {
			return wire.ErrMalformed
		}
		frame := make([]byte, size)
		if _, err := io.ReadFull(c.nc, frame); err != nil {
			return err
		}
		if err := c.handleFrame(frame); err != nil {
			return err
		}
	}
}

func (c *conn) handleFrame(frame []byte) error {
	if offersSMB2(frame) {
		return c.pointToSMB2()
	}
	// ⚠ Anything else that is not SMB2 ends here: the rest of SMB1, and encrypted
	// messages, which were not negotiated.
	parts, err := splitCompound(frame)
	if err != nil {
		return err
	}

	// CANCEL neither uses a credit nor gets a reply
	if len(parts) == 1 && parts[0].hdr.Command == wire.CmdCancel {
		return c.handleCancel(parts[0])
	}

	c.mu.Lock()
	for _, p := range parts {
		if !c.window.consume(p.hdr.MessageID, p.hdr.CreditCharge) {
			c.mu.Unlock()
			return errDrop
		}
	}
	c.mu.Unlock()

	if !c.known.Load() || mustRunInOrder(parts) {
		return c.runChain(parts)
	}

	// Requests of one connection run side by side: a slow file must not hold
	// up the rest, and clients do not depend on the order of completion.
	select {
	case c.work <- struct{}{}:
	case <-c.done:
		return net.ErrClosed
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() { <-c.work }()
		c.guard(func() {
			if err := c.runChain(parts); err != nil {
				c.shutdown()
			}
		})
	}()
	return nil
}

// mustRunInOrder picks out the commands that change what later requests see.
func mustRunInOrder(parts []*part) bool {
	for _, p := range parts {
		switch p.hdr.Command {
		case wire.CmdNegotiate, wire.CmdSessionSetup, wire.CmdLogoff, wire.CmdTreeConnect, wire.CmdTreeDisconnect:
			return true
		}
	}
	return false
}

// request is one command being handled.
type request struct {
	hdr   wire.Header
	raw   []byte
	sess  *session
	tree  *tree
	chain *chainState
}

// chainState carries the values related requests inherit.
type chainState struct {
	sessionID uint64
	treeID    uint32
	fileID    wire.FileID
	hasFile   bool
	createErr uint32
}

// response is what a handler returns.
type response struct {
	status  uint32
	body    []byte
	errData []byte
	async   *asyncOp
	after   func(raw []byte) // Sees the finished unsigned message
	signAs  *session         // Overrides r.sess, for the end of a login
}

func errorResponse(status uint32) *response { return &response{status: status} }

// mayTakeLong lists the commands that can outlast a client's patience: an
// upload at close, a listing of a remote folder.
var mayTakeLong = map[uint16]bool{
	wire.CmdCreate: true, wire.CmdClose: true, wire.CmdFlush: true, wire.CmdRead: true,
	wire.CmdWrite: true, wire.CmdQueryDirectory: true, wire.CmdQueryInfo: true, wire.CmdSetInfo: true,
}

// runChain handles a frame's requests in order and sends their responses as
// one frame.
//
// A last request that takes longer than PendingAfter is answered with
// STATUS_PENDING, and once more when it is done: a file that takes minutes to
// upload must not run into the client's timeout. (Only the last: what comes
// after a request needs its answer.)
//
// ⚠ STATUS_PENDING goes in a frame of its own, after the one with the responses
// before it. macOS opens a folder and lists it in one compound, and with both
// answers in one frame it said "RPC struct is bad" to every folder that took
// longer than PendingAfter to list (filex-windows-lab run 52424668621: 51 of 51,
// and none with two frames).
func (c *conn) runChain(parts []*part) error {
	chain := &chainState{}
	out := make([]*builtPart, 0, len(parts))
	asyncs := []*asyncOp{}
	for i, p := range parts {
		r := &request{hdr: p.hdr, raw: p.raw, chain: chain}
		related := p.hdr.Flags&wire.FlagRelated != 0
		var res *response
		if related && i == 0 {
			res = errorResponse(wire.StatusInvalidParameter)
		} else {
			if related {
				r.hdr.SessionID = chain.sessionID
				r.hdr.TreeID = chain.treeID
			}
			var err error
			if res, err = c.authorize(r); err != nil {
				return err
			}
		}
		if res == nil {
			if i < len(parts)-1 || !mayTakeLong[p.hdr.Command] {
				res = c.route(r)
			} else {
				res = c.routeSlow(r)
				if res == nil {
					return net.ErrClosed
				}
			}
		}

		chain.sessionID = r.hdr.SessionID
		chain.treeID = r.hdr.TreeID
		if p.hdr.Command == wire.CmdCreate && wire.IsError(res.status) {
			chain.createErr = res.status
		}
		out = append(out, c.buildPart(r, res))
		if res.async != nil {
			asyncs = append(asyncs, res.async)
		}
	}
	var err error
	if n := len(out) - 1; n > 0 && binary.LittleEndian.Uint32(out[n].msg[8:]) == wire.StatusPending {
		err = c.sendParts(out[:n])
		out = out[n:]
	}
	if err == nil {
		err = c.sendParts(out)
	}

	// Only now may the final responses go out, after their interim ones
	for _, op := range asyncs {
		close(op.ready)
		if op.cancelled {
			c.finishAsync(op, wire.StatusCancelled, nil)
		}
	}
	return err
}

// routeSlow runs a request, and answers for it with STATUS_PENDING when it is
// not done in time. Nil is a connection that ended meanwhile.
func (c *conn) routeSlow(r *request) *response {
	done := make(chan *response, 1)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		var res *response
		if !c.guard(func() { res = c.route(r) }) {
			res = errorResponse(wire.StatusInternalError)
		}
		done <- res
	}()
	timer := time.NewTimer(c.srv.cfg.PendingAfter)
	defer timer.Stop()
	select {
	case res := <-done:
		return res
	case <-c.done:
		return nil
	case <-timer.C:
	}
	select {
	case c.slow <- struct{}{}:
	default:
		// Too many already. This one keeps its place among the running ones.
		select {
		case res := <-done:
			return res
		case <-c.done:
			return nil
		}
	}
	op := c.newAsync(r)
	if op == nil {
		<-c.slow
		select {
		case res := <-done:
			return res
		case <-c.done:
			return nil
		}
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() { <-c.slow }()
		final := <-done
		if !c.finishAsyncResponse(op, final) {
			c.dropUnseenOpen(r, final)
		}
	}()
	return &response{status: wire.StatusPending, async: op}
}

// dropUnseenOpen closes the file a cancelled CREATE opened anyway. The client
// was told the open failed, so it would never close the handle itself.
func (c *conn) dropUnseenOpen(r *request, res *response) {
	if r.hdr.Command != wire.CmdCreate || res.status != wire.StatusOK || !r.chain.hasFile || r.sess == nil {
		return
	}
	if o := r.sess.take(r.chain.fileID); o != nil {
		_ = c.srv.closeOpen(o)
	}
}

// authorize does everything up to the handler of a request on a tree: it finds
// the session and the tree and proves that the request came from who logged in.
// A nil response and error mean r.sess and r.tree are set and route can run.
func (c *conn) authorize(r *request) (*response, error) {
	cmd := r.hdr.Command
	switch cmd {
	case wire.CmdNegotiate:
		return c.handleNegotiate(r)
	case wire.CmdSessionSetup:
		return c.handleSessionSetup(r)
	}

	c.mu.Lock()
	negotiated := c.negotiated
	sess := c.sessions[r.hdr.SessionID]
	c.mu.Unlock()
	if !negotiated {
		return nil, errDrop
	}
	if sess == nil || !sess.isValid() {
		return errorResponse(wire.StatusUserSessionDeleted), nil
	}

	// ⚠ Signing cannot be skipped: an unsigned or forged request means somebody
	// is in the middle, so the connection goes.
	if r.hdr.Flags&wire.FlagSigned == 0 || !sess.signer.Verify(r.raw) {
		c.srv.log("A request with a bad signature, closing the connection")
		return nil, errDrop
	}
	r.sess = sess

	switch cmd {
	case wire.CmdEcho:
		return &response{body: []byte{4, 0, 0, 0}}, nil
	case wire.CmdLogoff:
		return c.handleLogoff(r), nil
	case wire.CmdTreeConnect:
		return c.handleTreeConnect(r), nil
	case wire.CmdOplockBreak:
		// Read caching is taken back without asking, so there is never an
		// acknowledgment to wait for
		return errorResponse(wire.StatusInvalidOplockProtocol), nil
	}

	t := sess.tree(r.hdr.TreeID)
	if t == nil {
		return errorResponse(wire.StatusNetworkNameDeleted), nil
	}
	r.tree = t
	return nil, nil
}

// route runs the handler of an authorized request on a tree.
func (c *conn) route(r *request) *response {
	switch r.hdr.Command {
	case wire.CmdTreeDisconnect:
		return c.handleTreeDisconnect(r)
	case wire.CmdCreate:
		return c.handleCreate(r)
	case wire.CmdClose:
		return c.handleClose(r)
	case wire.CmdFlush:
		return c.handleFlush(r)
	case wire.CmdRead:
		return c.handleRead(r)
	case wire.CmdWrite:
		return c.handleWrite(r)
	case wire.CmdLock:
		return c.handleLock(r)
	case wire.CmdIoctl:
		return c.handleIoctl(r)
	case wire.CmdQueryDirectory:
		return c.handleQueryDirectory(r)
	case wire.CmdChangeNotify:
		return c.handleChangeNotify(r)
	case wire.CmdQueryInfo:
		return c.handleQueryInfo(r)
	case wire.CmdSetInfo:
		return c.handleSetInfo(r)
	}
	return errorResponse(wire.StatusNotImplemented)
}

// open finds the handle a request names, following "the previous file".
func (r *request) open(id wire.FileID) (*open, uint32) {
	if id.IsPrevious() {
		if r.chain.createErr != 0 {
			return nil, r.chain.createErr
		}
		if !r.chain.hasFile {
			return nil, wire.StatusInvalidParameter
		}
		id = r.chain.fileID
	}
	o := r.sess.open(id)
	if o == nil || o.tree != r.tree {
		return nil, wire.StatusFileClosed
	}
	r.chain.fileID = id
	r.chain.hasFile = true
	return o, wire.StatusOK
}

// checkCharge enforces the size limit and the multi credit rules: a big
// payload must be paid for.
func (r *request) checkCharge(size uint64) bool {
	if size == 0 {
		return true
	}
	return size <= maxTransact && uint64(max(r.hdr.CreditCharge, 1)) >= (size-1)/65536+1
}

// builtPart is a finished response, not yet signed.
type builtPart struct {
	buf   []byte // msg with room for the frame header in front
	msg   []byte
	sess  *session
	after func([]byte)
}

// responseBody returns the body to send. A response without one gets the
// error body, also used for interim responses. A status of the error class can
// still carry a real body: the NTLM challenge travels under
// STATUS_MORE_PROCESSING_REQUIRED.
func responseBody(res *response) []byte {
	if res.body != nil {
		return res.body
	}
	w := wire.NewWriter(9 + len(res.errData))
	w.U16(9)
	w.U16(0)
	w.U32(uint32(len(res.errData)))
	if len(res.errData) == 0 {
		w.U8(0)
	} else {
		w.Bytes(res.errData)
	}
	return w.B
}

func (c *conn) buildPart(r *request, res *response) *builtPart {
	body := responseBody(res)
	loginDone := r.hdr.Command == wire.CmdSessionSetup && res.status == wire.StatusOK
	c.mu.Lock()
	granted := c.window.grant(r.hdr.Credits, r.hdr.CreditCharge, loginDone)
	c.mu.Unlock()

	h := wire.Header{
		CreditCharge: r.hdr.CreditCharge,
		Status:       res.status,
		Command:      r.hdr.Command,
		Credits:      granted,
		Flags:        wire.FlagResponse | r.hdr.Flags&wire.FlagRelated,
		MessageID:    r.hdr.MessageID,
		TreeID:       r.hdr.TreeID,
		SessionID:    r.hdr.SessionID,
	}
	if res.async != nil {
		h.Flags |= wire.FlagAsync
		h.AsyncID = res.async.asyncID
	}

	// Four bytes of room in front, so that a response on its own can become
	// the frame without another copy
	buf := make([]byte, 4+wire.HeaderSize+len(body))
	msg := buf[4:]
	h.Put(msg)
	copy(msg[wire.HeaderSize:], body)

	sess := r.sess
	if res.signAs != nil {
		sess = res.signAs
	}
	if res.status == wire.StatusPending {
		sess = nil // An interim response is not signed
	}
	return &builtPart{buf: buf, msg: msg, sess: sess, after: res.after}
}

// putFrameSize writes the four bytes in front of a message of n bytes.
func putFrameSize(frame []byte, n int) {
	binary.BigEndian.PutUint32(frame, uint32(n))
}

// sendParts links the parts of a compound, signs each one over its final
// bytes, and queues the frame.
func (c *conn) sendParts(parts []*builtPart) error {
	total := 0
	for i, p := range parts {
		if i < len(parts)-1 {
			if rem := len(p.msg) % 8; rem != 0 {
				p.msg = append(p.msg, make([]byte, 8-rem)...)
			}
			binary.LittleEndian.PutUint32(p.msg[20:], uint32(len(p.msg)))
		}
		total += len(p.msg)
	}
	for _, p := range parts {
		if p.after != nil {
			p.after(p.msg)
		}
		if p.sess != nil {
			p.sess.signer.Sign(p.msg)
		}
	}
	var frame []byte
	if len(parts) == 1 {
		frame = parts[0].buf
	} else {
		frame = make([]byte, 4, 4+total)
		for _, p := range parts {
			frame = append(frame, p.msg...)
		}
	}
	putFrameSize(frame, total)
	return c.queue(frame)
}

// sendMessage sends one message on its own, signed when sess is given.
func (c *conn) sendMessage(h wire.Header, body []byte, sess *session) error {
	frame := make([]byte, 4+wire.HeaderSize+len(body))
	msg := frame[4:]
	h.Put(msg)
	copy(msg[wire.HeaderSize:], body)
	if sess != nil {
		sess.signer.Sign(msg)
	}
	putFrameSize(frame, len(msg))
	return c.queue(frame)
}

// queue hands a finished frame to the writer.
func (c *conn) queue(frame []byte) error {
	select {
	case c.sendq <- frame:
		return nil
	case <-c.done:
		return net.ErrClosed
	}
}

// closeAll runs when the connection is gone, and frees what the client held.
func (c *conn) closeAll() {
	c.mu.Lock()
	list := make([]*session, 0, len(c.sessions))
	for _, s := range c.sessions {
		list = append(list, s)
	}
	c.sessions = map[uint64]*session{}
	c.mu.Unlock()
	for _, s := range list {
		s.end(c.srv)
	}
}

// asyncOp is a request answered in two steps: an interim STATUS_PENDING now,
// and the real response later.
type asyncOp struct {
	asyncID   uint64
	hdr       wire.Header
	sess      *session
	ready     chan struct{} // Closed once the interim response is queued
	finished  chan struct{}
	once      sync.Once
	cancelled bool
}

// newAsync registers a request that will be answered later, or answers nil when
// the connection has too many of them.
func (c *conn) newAsync(r *request) *asyncOp {
	op := &asyncOp{
		asyncID:  c.nextAsync.Add(1),
		hdr:      r.hdr,
		sess:     r.sess,
		ready:    make(chan struct{}),
		finished: make(chan struct{}),
	}
	c.pendMu.Lock()
	defer c.pendMu.Unlock()
	if len(c.pending) >= maxPending {
		return nil
	}
	c.pending[op.asyncID] = op
	c.pendingByMsg[op.hdr.MessageID] = op
	if _, early := c.earlyCancels[op.hdr.MessageID]; early {
		delete(c.earlyCancels, op.hdr.MessageID)
		op.cancelled = true
	}
	return op
}

// finishAsync sends the final response of an operation, once.
func (c *conn) finishAsync(op *asyncOp, status uint32, body []byte) {
	c.finishAsyncResponse(op, &response{status: status, body: body})
}

// finishAsyncResponse sends the final response of an operation, once. It
// reports false when another response, such as a cancel, already went out.
func (c *conn) finishAsyncResponse(op *asyncOp, res *response) bool {
	sent := false
	op.once.Do(func() {
		sent = true
		close(op.finished)
		c.pendMu.Lock()
		delete(c.pending, op.asyncID)
		delete(c.pendingByMsg, op.hdr.MessageID)
		c.pendMu.Unlock()

		// The client must see the interim response first
		select {
		case <-op.ready:
		case <-c.done:
			return
		}
		_ = c.sendMessage(wire.Header{
			CreditCharge: op.hdr.CreditCharge,
			Status:       res.status,
			Command:      op.hdr.Command,
			Flags:        wire.FlagResponse | wire.FlagAsync,
			MessageID:    op.hdr.MessageID,
			AsyncID:      op.asyncID,
			SessionID:    op.hdr.SessionID,
		}, responseBody(res), op.sess)
	})
	return sent
}

func (c *conn) handleCancel(p *part) error {
	c.mu.Lock()
	sess := c.sessions[p.hdr.SessionID]
	c.mu.Unlock()
	if sess == nil || !sess.isValid() {
		return nil
	}
	if p.hdr.Flags&wire.FlagSigned == 0 || !sess.signer.Verify(p.raw) {
		return errDrop
	}

	c.pendMu.Lock()
	var op *asyncOp
	if p.hdr.Flags&wire.FlagAsync != 0 {
		op = c.pending[p.hdr.AsyncID]
	} else {
		op = c.pendingByMsg[p.hdr.MessageID]
		if op == nil {
			// It may still be on its way to a worker. Most are only late: the
			// request was answered already.
			if len(c.earlyCancels) >= maxPending {
				clear(c.earlyCancels)
			}
			c.earlyCancels[p.hdr.MessageID] = struct{}{}
		}
	}
	c.pendMu.Unlock()

	if op != nil && op.sess == sess {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.finishAsync(op, wire.StatusCancelled, nil)
		}()
	}
	return nil
}
