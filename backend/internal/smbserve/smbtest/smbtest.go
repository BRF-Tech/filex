// Package smbtest is an SMB client for tests of internal/smbserve and of what
// is built on it: it sends what no ordinary client would, and what go-smb2 has
// no call for - compounds, share modes, locks, a rename over a file.
package smbtest

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/auth"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/crypt"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// Client is one connection to a server. It speaks the protocol byte by byte.
type Client struct {
	T         testing.TB
	Conn      net.Conn
	MessageID uint64
	Session   uint64
	Tree      uint32
	Signer    *crypt.Signer
	preauth   [64]byte
}

// Reply is one answer of the server.
type Reply struct {
	Header wire.Header
	Body   []byte
	Raw    []byte
}

// WriteFrame sends one message or compound.
func (c *Client) WriteFrame(msg []byte) {
	c.T.Helper()
	f := make([]byte, 4+len(msg))
	f[1], f[2], f[3] = byte(len(msg)>>16), byte(len(msg)>>8), byte(len(msg))
	copy(f[4:], msg)
	if _, err := c.Conn.Write(f); err != nil {
		c.T.Fatalf("write: %v", err)
	}
}

// ReadFrame reads one.
func (c *Client) ReadFrame() []byte {
	c.T.Helper()
	c.Conn.SetReadDeadline(time.Now().Add(time.Minute))
	head := make([]byte, 4)
	if _, err := io.ReadFull(c.Conn, head); err != nil {
		c.T.Fatalf("read: %v", err)
	}
	f := make([]byte, int(head[1])<<16|int(head[2])<<8|int(head[3]))
	if _, err := io.ReadFull(c.Conn, f); err != nil {
		c.T.Fatalf("read: %v", err)
	}
	return f
}

// ParseReplies splits a frame into its compound parts.
func ParseReplies(t testing.TB, f []byte) []Reply {
	t.Helper()
	out := []Reply{}
	for {
		h, err := wire.ParseHeader(f)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		end := len(f)
		if h.NextCommand != 0 {
			end = int(h.NextCommand)
		}
		out = append(out, Reply{Header: h, Body: f[wire.HeaderSize:end], Raw: f[:end]})
		if h.NextCommand == 0 {
			return out
		}
		f = f[end:]
	}
}

// Message makes a request that is not signed yet.
func (c *Client) Message(cmd uint16, body []byte, flags uint32) []byte {
	h := wire.Header{Command: cmd, Credits: 8, CreditCharge: 1, MessageID: c.MessageID, SessionID: c.Session, TreeID: c.Tree, Flags: flags}
	c.MessageID++
	msg := make([]byte, wire.HeaderSize+len(body))
	h.Put(msg)
	copy(msg[wire.HeaderSize:], body)
	return msg
}

// Call sends one signed request and returns its reply, skipping interim ones.
func (c *Client) Call(cmd uint16, body []byte) Reply {
	c.T.Helper()
	msg := c.Message(cmd, body, 0)
	if c.Signer != nil {
		c.Signer.Sign(msg)
	}
	c.WriteFrame(msg)
	for {
		r := ParseReplies(c.T, c.ReadFrame())[0]
		if r.Header.Status != wire.StatusPending {
			c.Verify(r)
			return r
		}
	}
}

// Verify checks the signature of a reply.
func (c *Client) Verify(r Reply) {
	c.T.Helper()
	if c.Signer == nil || r.Header.Status == wire.StatusPending {
		return
	}
	if r.Header.Flags&wire.FlagSigned == 0 {
		c.T.Fatalf("command %d: reply is not signed (status %x)", r.Header.Command, r.Header.Status)
	}
	if !c.Signer.Verify(r.Raw) {
		c.T.Fatalf("command %d: reply signature is wrong", r.Header.Command)
	}
}

// NegotiateRequest is the body of that request.
func NegotiateRequest(signing uint16, dialects ...uint16) []byte {
	w := wire.NewWriter(64)
	w.U16(36)
	w.U16(uint16(len(dialects)))
	w.U16(wire.SigningEnabled)
	w.U16(0)
	w.U32(0)
	w.Zero(16)
	ctxAt := w.Len()
	w.U32(0)
	w.U16(0)
	w.U16(0)
	for _, d := range dialects {
		w.U16(d)
	}
	for _, d := range dialects {
		if d == wire.Dialect311 {
			w.Align(8)
			for (wire.HeaderSize+w.Len())%8 != 0 {
				w.U8(0)
			}
			binary.LittleEndian.PutUint32(w.B[ctxAt:], uint32(wire.HeaderSize+w.Len()))
			binary.LittleEndian.PutUint16(w.B[ctxAt+4:], 2)
			w.U16(wire.CtxPreauthIntegrity)
			w.U16(38)
			w.U32(0)
			w.U16(1)
			w.U16(32)
			w.U16(wire.HashSHA512)
			w.Zero(32)
			w.Align(8)
			w.U16(wire.CtxSigning)
			w.U16(4)
			w.U32(0)
			w.U16(1)
			w.U16(signing)
		}
	}
	return w.B
}

// SessionSetupRequest is the body of that request.
func SessionSetupRequest(token []byte) []byte {
	w := wire.NewWriter(24 + len(token))
	w.U16(25)
	w.U8(0)
	w.U8(1)
	w.U32(0)
	w.U32(0)
	w.U16(wire.HeaderSize + 24)
	w.U16(uint16(len(token)))
	w.U64(0)
	w.Bytes(token)
	return w.B
}

// Dial connects and negotiates.
func Dial(t testing.TB, addr string) *Client {
	t.Helper()
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	c := &Client{T: t, Conn: nc}
	c.Negotiate()
	return c
}

// AskInSMB1 is what Windows and macOS open a connection with to find out
// whether the server speaks SMB2, byte for byte.
func AskInSMB1(dialects ...string) []byte {
	b := append([]byte("\xffSMB\x72\x00\x00\x00\x00\x18\x53\xc8"), make([]byte, 12)...)
	b = append(b, "\xff\xff\xff\xfe\x00\x00\x00\x00\x00"...)
	names := ""
	for _, d := range dialects {
		names += "\x02" + d + "\x00"
	}
	return append(binary.LittleEndian.AppendUint16(b, uint16(len(names))), names...)
}

// Negotiate sends the SMB2 NEGOTIATE of a client that speaks 2.1 and 3.1.1.
func (c *Client) Negotiate() {
	t := c.T
	t.Helper()
	neg := c.Message(wire.CmdNegotiate, NegotiateRequest(wire.SigningAESGMAC, 0x0210, wire.Dialect311), 0)
	c.WriteFrame(neg)
	reply := c.ReadFrame()
	if r := ParseReplies(t, reply)[0]; r.Header.Status != 0 {
		t.Fatalf("negotiate: %x", r.Header.Status)
	}
	c.preauth = crypt.PreauthHash(crypt.PreauthHash([64]byte{}, neg), reply)
}

// Login logs in and connects the share.
func Login(t testing.TB, addr, share, username, password string) *Client {
	t.Helper()
	c := Dial(t, addr)
	c.LogIn(share, username, password)
	return c
}

// LogIn does the same on a connection that has negotiated.
func (c *Client) LogIn(share, username, password string) {
	t := c.T
	t.Helper()
	session, key := login(t, c, username, password)
	c.Session = session
	signer, err := crypt.NewSigner(wire.SigningAESGMAC, key)
	if err != nil {
		t.Fatal(err)
	}
	c.Signer = signer
	r := c.Connect(`\\localhost\` + share)
	if r.Header.Status != 0 {
		t.Fatalf("tree connect: %x", r.Header.Status)
	}
	c.Tree = r.Header.TreeID
}

// Connect connects a share.
func (c *Client) Connect(share string) Reply {
	path := wire.EncodeUTF16(share)
	w := wire.NewWriter(8 + len(path))
	w.U16(9)
	w.U16(0)
	w.U16(wire.HeaderSize + 8)
	w.U16(uint16(len(path)))
	w.Bytes(path)
	return c.Call(wire.CmdTreeConnect, w.B)
}

// login plays a full NTLMv2 login and returns the signing key, which
// also proves the preauth hash of both sides agrees.
func login(t testing.TB, c *Client, username, password string) (uint64, []byte) {
	t.Helper()
	first := c.Message(wire.CmdSessionSetup, SessionSetupRequest(auth.TestNegotiateMessage()), 0)
	c.WriteFrame(first)
	raw := c.ReadFrame()
	r := ParseReplies(t, raw)[0]
	if r.Header.Status != wire.StatusMoreProcessingRequired {
		t.Fatalf("session setup: %x", r.Header.Status)
	}
	session := r.Header.SessionID
	c.preauth = crypt.PreauthHash(crypt.PreauthHash(c.preauth, first), raw)

	token := r.Body[8:]
	authMsg, sessionKey := auth.TestAuthenticateMessage(username, password, token)

	c.Session = session
	second := c.Message(wire.CmdSessionSetup, SessionSetupRequest(authMsg), 0)
	c.WriteFrame(second)
	c.preauth = crypt.PreauthHash(c.preauth, second)
	final := ParseReplies(t, c.ReadFrame())[0]
	if final.Header.Status != 0 {
		t.Fatalf("session setup: %x", final.Header.Status)
	}
	key := crypt.SigningKey(sessionKey, c.preauth)
	signer, _ := crypt.NewSigner(wire.SigningAESGMAC, key)
	if final.Header.Flags&wire.FlagSigned == 0 || !signer.Verify(final.Raw) {
		t.Fatal("the final SESSION_SETUP must be signed with the derived key")
	}
	return session, key
}

// Opts is how a file is opened.
type Opts struct {
	Access, Share, Disposition, Options uint32
}

// CreateBody is the body of that request.
func CreateBody(name string, o Opts) []byte {
	encoded := wire.EncodeUTF16(name)
	w := wire.NewWriter(56 + len(encoded))
	w.U16(57)
	w.U8(0)
	w.U8(0)
	w.U32(2)
	w.Zero(16)
	w.U32(o.Access)
	w.U32(0)
	w.U32(o.Share)
	w.U32(o.Disposition)
	w.U32(o.Options)
	w.U16(wire.HeaderSize + 56)
	w.U16(uint16(len(encoded)))
	w.U32(0)
	w.U32(0)
	w.Bytes(encoded)
	if len(encoded) == 0 {
		w.U8(0)
	}
	return w.B
}

// Create opens a file.
func (c *Client) Create(name string, o Opts) (wire.FileID, uint32) {
	c.T.Helper()
	r := c.Call(wire.CmdCreate, CreateBody(name, o))
	var id wire.FileID
	if r.Header.Status == 0 {
		copy(id[:], r.Body[64:80])
	}
	return id, r.Header.Status
}

// CloseBody is the body of that request.
func CloseBody(id wire.FileID) []byte {
	w := wire.NewWriter(24)
	w.U16(24)
	w.U16(0)
	w.U32(0)
	w.Bytes(id[:])
	return w.B
}

// Close closes one.
func (c *Client) Close(id wire.FileID) uint32 {
	c.T.Helper()
	return c.Call(wire.CmdClose, CloseBody(id)).Header.Status
}

// WriteBody is the body of that request.
func WriteBody(id wire.FileID, offset uint64, data []byte) []byte {
	w := wire.NewWriter(48 + len(data))
	w.U16(49)
	w.U16(wire.HeaderSize + 48)
	w.U32(uint32(len(data)))
	w.U64(offset)
	w.Bytes(id[:])
	w.U32(0)
	w.U32(0)
	w.U16(0)
	w.U16(0)
	w.U32(0)
	w.Bytes(data)
	return w.B
}

// ReadBody is the body of that request.
func ReadBody(id wire.FileID, offset uint64, length uint32) []byte {
	w := wire.NewWriter(49)
	w.U16(49)
	w.U8(0)
	w.U8(0)
	w.U32(length)
	w.U64(offset)
	w.Bytes(id[:])
	w.U32(0)
	w.U32(0)
	w.U32(0)
	w.U16(0)
	w.U16(0)
	w.U8(0)
	return w.B
}

// LockBody is the body of that request.
func LockBody(id wire.FileID, offset, length uint64, flags uint32) []byte {
	w := wire.NewWriter(48)
	w.U16(48)
	w.U16(1)
	w.U32(0)
	w.Bytes(id[:])
	w.U64(offset)
	w.U64(length)
	w.U32(flags)
	w.U32(0)
	return w.B
}

// SetInfoBody is the body of that request.
func SetInfoBody(id wire.FileID, class uint8, data []byte) []byte {
	w := wire.NewWriter(32 + len(data))
	w.U16(33)
	w.U8(wire.InfoFile)
	w.U8(class)
	w.U32(uint32(len(data)))
	w.U16(wire.HeaderSize + 32)
	w.U16(0)
	w.U32(0)
	w.Bytes(id[:])
	w.Bytes(data)
	return w.B
}

// QueryDirBody is the body of that request.
func QueryDirBody(id wire.FileID, class uint8, flags uint8, pattern string) []byte {
	encoded := wire.EncodeUTF16(pattern)
	w := wire.NewWriter(32 + len(encoded))
	w.U16(33)
	w.U8(class)
	w.U8(flags)
	w.U32(0)
	w.Bytes(id[:])
	w.U16(wire.HeaderSize + 32)
	w.U16(uint16(len(encoded)))
	w.U32(65536)
	w.Bytes(encoded)
	return w.B
}

// NotifyBody is the body of that request.
func NotifyBody(id wire.FileID) []byte {
	w := wire.NewWriter(32)
	w.U16(32)
	w.U16(0)
	w.U32(4096)
	w.Bytes(id[:])
	w.U32(0x17)
	w.U32(0)
	return w.B
}

// Watch has the folder name watched ("" is the share) and answers how to wait
// for what is said of it: whether it was told to list the folder again.
func (c *Client) Watch(name string) (listAgain func() bool) {
	c.T.Helper()
	const shareAll = 7
	dir, st := c.Create(name, Opts{Access: wire.FileReadData, Share: shareAll, Disposition: wire.DispositionOpen})
	if st != 0 {
		c.T.Fatalf("open the folder %q: %x", name, st)
	}
	m := c.Message(wire.CmdChangeNotify, NotifyBody(dir), 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	if st := ParseReplies(c.T, c.ReadFrame())[0].Header.Status; st != wire.StatusPending {
		c.T.Fatalf("watch the folder %q: %x", name, st)
	}
	return func() bool {
		c.T.Helper()
		return ParseReplies(c.T, c.ReadFrame())[0].Header.Status == wire.StatusNotifyEnumDir
	}
}

// QueryInfoBody is the body of that request.
func QueryInfoBody(id wire.FileID, infoType, class uint8, additional uint32) []byte {
	w := wire.NewWriter(40)
	w.U16(41)
	w.U8(infoType)
	w.U8(class)
	w.U32(65536)
	w.U16(0)
	w.U16(0)
	w.U32(0)
	w.U32(additional)
	w.U32(0)
	w.Bytes(id[:])
	w.U8(0)
	return w.B
}
