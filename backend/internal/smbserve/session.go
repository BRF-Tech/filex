package smbserve

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/auth"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/crypt"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/rpc"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// session is one login on a connection.
type session struct {
	id       uint64
	exchange *auth.Exchange
	preauth  [64]byte

	mu       sync.Mutex
	valid    bool
	signer   *crypt.Signer // Set before valid, never changed
	trees    map[uint32]*tree
	nextTree uint32
	opens    map[wire.FileID]*open
}

func (s *session) isValid() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.valid
}

func (s *session) tree(id uint32) *tree {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trees[id]
}

func (s *session) open(id wire.FileID) *open {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opens[id]
}

// take removes an open from the session, for whoever closes it. Nil is one
// that somebody else has taken already.
func (s *session) take(id wire.FileID) *open {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.opens[id]
	delete(s.opens, id)
	return o
}

// tree is one connected share.
type tree struct {
	id    uint32
	share *Served // Nil on IPC$
}

func (t *tree) isIPC() bool { return t.share == nil }

func (c *conn) negotiateBody(dialect uint16, contexts [][]byte) []byte {
	token := auth.NegotiateToken()
	const fixed = 64
	w := wire.NewWriter(fixed + len(token) + 128)
	w.U16(65)
	w.U16(wire.SigningEnabled | wire.SigningRequired)
	w.U16(dialect)
	w.U16(uint16(len(contexts)))
	w.Bytes(c.srv.guid[:])
	w.U32(wire.CapLargeMTU | wire.CapLeasing)
	w.U32(maxTransact)
	w.U32(maxTransact)
	w.U32(maxTransact)
	w.U64(wire.Filetime(time.Now()))
	w.U64(0) // Server start time, not reported
	w.U16(wire.HeaderSize + fixed)
	w.U16(uint16(len(token)))
	ctxOffsetAt := w.Len()
	w.U32(0)
	w.Bytes(token)
	if len(contexts) == 0 {
		return w.B
	}

	// Offsets count from the start of the header, which is 8 byte aligned
	w.Align(8)
	binary.LittleEndian.PutUint32(w.B[ctxOffsetAt:], uint32(wire.HeaderSize+w.Len()))
	for i, ctx := range contexts {
		if i > 0 {
			w.Align(8)
		}
		w.Bytes(ctx)
	}
	return w.B
}

// offersSMB2 reports whether a frame is the NEGOTIATE of SMB1 with SMB2 among
// its dialects.
func offersSMB2(frame []byte) bool {
	return bytes.HasPrefix(frame, []byte("\xffSMB\x72")) && bytes.Contains(frame, []byte("\x02SMB 2.???\x00"))
}

// pointToSMB2 answers such a frame with "ask again in SMB2".
//
// ⚠ Windows opens every connection to another port than 445 with that frame, and
// a server that does not answer it cannot be connected ("The specified network
// name is no longer available"). Nothing is agreed on here: the client goes on
// with a whole SMB2 NEGOTIATE, and that one is held to 3.1.1.
func (c *conn) pointToSMB2() error {
	c.mu.Lock()
	first := !c.negotiated && c.window.consume(0, 1)
	c.mu.Unlock()
	if !first {
		return errDrop
	}
	r := &request{hdr: wire.Header{Command: wire.CmdNegotiate}, chain: &chainState{}}
	return c.sendParts([]*builtPart{c.buildPart(r, &response{body: c.negotiateBody(wire.DialectAskAgain, nil)})})
}

func negotiateContext(kind uint16, data []byte) []byte {
	w := wire.NewWriter(8 + len(data))
	w.U16(kind)
	w.U16(uint16(len(data)))
	w.U32(0)
	w.Bytes(data)
	return w.B
}

// contextOf returns the data of the one context of a kind. Two of a kind are
// malformed.
func contextOf(q *wire.NegotiateRequest, kind uint16) (data []byte, found, ok bool) {
	for _, ctx := range q.Contexts {
		if ctx.Type != kind {
			continue
		}
		if found {
			return nil, true, false
		}
		data, found = ctx.Data, true
	}
	return data, found, true
}

// handleNegotiate settles on SMB 3.1.1 or on nothing.
func (c *conn) handleNegotiate(r *request) (*response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.negotiated {
		return nil, errDrop
	}
	q, err := wire.ParseNegotiate(r.raw)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(q.Dialects, wire.Dialect311) {
		return errorResponse(wire.StatusNotSupported), nil
	}

	data, found, ok := contextOf(q, wire.CtxPreauthIntegrity)
	if !found || !ok {
		return errorResponse(wire.StatusInvalidParameter), nil
	}
	if hashes, ok := wire.PreauthHashes(data); !ok || !slices.Contains(hashes, wire.HashSHA512) {
		return errorResponse(wire.StatusInvalidParameter), nil
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	preauth := wire.NewWriter(38)
	preauth.U16(1)
	preauth.U16(uint16(len(salt)))
	preauth.U16(wire.HashSHA512)
	preauth.Bytes(salt)
	contexts := [][]byte{negotiateContext(wire.CtxPreauthIntegrity, preauth.B)}

	// Without the signing context a 3.1.1 client signs with AES-CMAC
	c.signAlgo = wire.SigningAESCMAC
	data, found, ok = contextOf(q, wire.CtxSigning)
	if !ok {
		return errorResponse(wire.StatusInvalidParameter), nil
	}
	if found {
		offered, ok := wire.SigningAlgorithms(data)
		if !ok {
			return errorResponse(wire.StatusInvalidParameter), nil
		}
		switch {
		case slices.Contains(offered, wire.SigningAESGMAC):
			c.signAlgo = wire.SigningAESGMAC // By far the faster one
		case slices.Contains(offered, wire.SigningAESCMAC):
		default:
			return errorResponse(wire.StatusNotSupported), nil
		}
		w := wire.NewWriter(4)
		w.U16(1)
		w.U16(c.signAlgo)
		contexts = append(contexts, negotiateContext(wire.CtxSigning, w.B))
	}
	// Encryption is not answered, which is how a server declines it: the bytes
	// never leave this computer, and every message is signed.

	c.clientGUID = q.ClientGUID
	c.preauth = crypt.PreauthHash([64]byte{}, r.raw)
	c.negotiated = true
	return &response{body: c.negotiateBody(wire.Dialect311, contexts), after: func(raw []byte) {
		c.mu.Lock()
		c.preauth = crypt.PreauthHash(c.preauth, raw)
		c.mu.Unlock()
	}}, nil
}

func randomSessionID() (uint64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return max(binary.LittleEndian.Uint64(b[:])&^(1<<63), 1), nil
}

// lookup answers for the one account there is.
func (s *Server) lookup(username string) (string, []byte, bool) {
	given, own := []byte(strings.ToLower(username)), []byte(strings.ToLower(s.cfg.Username))
	if subtle.ConstantTimeCompare(given, own) != 1 {
		return "", nil, false
	}
	return s.cfg.Username, s.ntHash, true
}

func (c *conn) handleSessionSetup(r *request) (*response, error) {
	c.mu.Lock()
	negotiated := c.negotiated
	c.mu.Unlock()
	if !negotiated {
		return nil, errDrop
	}
	q, err := wire.ParseSessionSetup(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter), nil
	}
	if q.Flags&0x01 != 0 {
		// Binding a session to a second channel is multichannel, not offered
		return errorResponse(wire.StatusRequestNotAccepted), nil
	}

	sess, res, err := c.sessionFor(r)
	if sess == nil {
		return res, err
	}
	r.hdr.SessionID = sess.id
	sess.preauth = crypt.PreauthHash(sess.preauth, r.raw)

	token, done, err := sess.exchange.Step(q.Token)
	if err != nil {
		return c.loginFailed(sess, err)
	}
	if !done {
		return &response{
			status: wire.StatusMoreProcessingRequired,
			body:   sessionSetupBody(token),
			after:  func(raw []byte) { sess.preauth = crypt.PreauthHash(sess.preauth, raw) },
		}, nil
	}

	c.mu.Lock()
	algorithm := c.signAlgo
	c.mu.Unlock()
	signer, err := crypt.NewSigner(algorithm, crypt.SigningKey(sess.exchange.SessionKey(), sess.preauth))
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	sess.signer = signer
	sess.valid = true
	sess.exchange = nil
	sess.mu.Unlock()

	if c.known.CompareAndSwap(false, true) {
		// No idle limit once logged in: a file manager holds a quiet connection
		// for as long as a window is open
		_ = c.nc.SetReadDeadline(time.Time{})
	}
	// A client back after a lost connection names the session it had, which
	// this server may not have noticed is dead. Its files are still open here
	// and would refuse the client its own document.
	c.srv.endSession(c, q.PreviousSessionID)
	return &response{body: sessionSetupBody(token), signAs: sess}, nil
}

// endSession ends a session of another connection. The caller has logged in,
// and there is one account, so it was the same user's.
func (s *Server) endSession(but *conn, id uint64) {
	if id == 0 {
		return
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		if c != but {
			conns = append(conns, c)
		}
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.mu.Lock()
		sess := c.sessions[id]
		if sess != nil && sess.isValid() {
			delete(c.sessions, id)
		} else {
			sess = nil
		}
		c.mu.Unlock()
		if sess != nil {
			sess.end(s)
		}
	}
}

// sessionFor finds or starts the session of a SESSION_SETUP. A nil session
// means the response is already decided.
func (c *conn) sessionFor(r *request) (*session, *response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if r.hdr.SessionID != 0 {
		sess := c.sessions[r.hdr.SessionID]
		if sess == nil {
			return nil, errorResponse(wire.StatusUserSessionDeleted), nil
		}
		if sess.isValid() {
			// Re-authentication is not needed for NTLM, and a client asking
			// for it just logs in on a new session
			return nil, errorResponse(wire.StatusRequestNotAccepted), nil
		}
		return sess, nil, nil
	}

	if len(c.sessions) >= maxSessions {
		return nil, errorResponse(wire.StatusInsufficientResources), nil
	}
	id, err := randomSessionID()
	if err != nil {
		return nil, nil, err
	}
	exchange, err := auth.NewExchange(auth.Identity{
		NetbiosName: serverName,
		NetbiosDom:  serverName,
		DNSName:     "localhost",
		DNSDomain:   "localhost",
	}, c.srv.lookup)
	if err != nil {
		return nil, nil, err
	}
	sess := &session{
		id:       id,
		exchange: exchange,
		preauth:  c.preauth,
		trees:    map[uint32]*tree{},
		opens:    map[wire.FileID]*open{},
		nextTree: 1,
	}
	c.sessions[id] = sess
	return sess, nil, nil
}

func (c *conn) loginFailed(sess *session, err error) (*response, error) {
	c.mu.Lock()
	delete(c.sessions, sess.id)
	c.failed++
	last := c.failed >= maxLoginTries
	c.mu.Unlock()
	c.srv.log("A login was refused")
	if last {
		return nil, errDrop
	}
	if errors.Is(err, auth.ErrBadToken) {
		return errorResponse(wire.StatusInvalidParameter), nil
	}
	return errorResponse(wire.StatusLogonFailure), nil
}

func sessionSetupBody(token []byte) []byte {
	w := wire.NewWriter(8 + len(token))
	w.U16(9)
	w.U16(0) // Neither a guest nor anonymous
	w.U16(wire.HeaderSize + 8)
	w.U16(uint16(len(token)))
	w.Bytes(token)
	return w.B
}

func (c *conn) handleLogoff(r *request) *response {
	c.mu.Lock()
	delete(c.sessions, r.sess.id)
	c.mu.Unlock()
	r.sess.end(c.srv)
	return &response{body: []byte{4, 0, 0, 0}}
}

// shareNoCaching is SMB2_SHAREFLAG_NO_CACHING: Windows must not keep files of
// the drive for offline use, which would put the content of an encrypted folder
// on the disk.
const shareNoCaching uint32 = 0x30

func (c *conn) handleTreeConnect(r *request) *response {
	path, err := wire.ParseTreeConnect(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	name := path[strings.LastIndexByte(path, '\\')+1:]

	t := &tree{}
	shareType, flags, maximal := wire.ShareTypeDisk, shareNoCaching, uint32(0x001F00A9)
	switch {
	case strings.EqualFold(name, "IPC$"):
		shareType, flags = wire.ShareTypePipe, 0
	default:
		if t.share = c.srv.served(name); t.share == nil {
			return errorResponse(wire.StatusBadNetworkName)
		}
		maximal = maximalAccess(t.share)
	}

	sess := r.sess
	sess.mu.Lock()
	if t.share != nil && t.share.gone.Load() {
		sess.mu.Unlock()
		return errorResponse(wire.StatusBadNetworkName)
	}
	if len(sess.trees) >= maxTrees {
		sess.mu.Unlock()
		return errorResponse(wire.StatusInsufficientResources)
	}
	t.id = sess.nextTree
	sess.nextTree++
	sess.trees[t.id] = t
	sess.mu.Unlock()
	r.hdr.TreeID = t.id

	w := wire.NewWriter(16)
	w.U16(16)
	w.U8(shareType)
	w.U8(0)
	w.U32(flags)
	w.U32(0) // Share capabilities
	w.U32(maximal)
	return &response{body: w.B}
}

func (c *conn) handleTreeDisconnect(r *request) *response {
	c.srv.closeOpens(r.sess.disconnect(func(t *tree) bool { return t == r.tree }))
	return &response{body: []byte{4, 0, 0, 0}}
}

// disconnect takes the trees that match, and what is open on them, off the
// session. The caller closes the files.
func (s *session) disconnect(match func(*tree) bool) []*open {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.trees {
		if match(t) {
			delete(s.trees, id)
		}
	}
	list := []*open{}
	for id, o := range s.opens {
		if match(o.tree) {
			list = append(list, o)
			delete(s.opens, id)
		}
	}
	return list
}

// end ends a session and closes its files. From here on nothing can be opened
// on it any more (register).
func (s *session) end(srv *Server) {
	s.mu.Lock()
	list := make([]*open, 0, len(s.opens))
	for _, o := range s.opens {
		list = append(list, o)
	}
	s.opens = map[wire.FileID]*open{}
	s.trees = map[uint32]*tree{}
	s.valid = false
	s.mu.Unlock()
	srv.closeOpens(list)
}

// closeOpens closes files nobody waits for the answer about, a few at a time:
// each may be an upload.
func (s *Server) closeOpens(list []*open) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, o := range list {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer func() {
				if recover() != nil {
					s.log("A file could not be closed (" + panicSite() + ")")
				}
			}()
			_ = s.closeOpen(o)
		}()
	}
	wg.Wait()
}

// rpcEnv describes this server to a named pipe.
func (s *Server) rpcEnv() *rpc.Env {
	return &rpc.Env{
		ServerName: serverName,
		Workgroup:  workgroup,
		Shares: func() []rpc.ShareEntry {
			list := []rpc.ShareEntry{}
			for _, name := range s.shareNames() {
				list = append(list, rpc.ShareEntry{Name: name, Type: rpc.TypeDisk})
			}
			return append(list, rpc.ShareEntry{Name: "IPC$", Comment: "IPC Service", Type: rpc.TypeIPC})
		},
	}
}
