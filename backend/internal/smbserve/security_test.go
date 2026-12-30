package smbserve

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/auth"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/crypt"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
	"github.com/brf-tech/filex/backend/internal/smbserve/smbtest"
)

// ended reports whether the server ended the connection.
func ended(nc net.Conn) bool {
	_ = nc.SetReadDeadline(time.Now().Add(3 * time.Second))
	for b := make([]byte, 4096); ; {
		if _, err := nc.Read(b); err != nil {
			var ne net.Error
			return !errors.As(err, &ne) || !ne.Timeout()
		}
	}
}

const (
	readWrite = wire.FileReadData | wire.FileWriteData | wire.FileReadAttributes | wire.AccessDelete
	shareAll  = wire.ShareRead | wire.ShareWrite | wire.ShareDelete
)

func TestItListensOnThisComputerOnly(t *testing.T) {
	h := newHarness(t)
	for _, l := range h.srv.listeners {
		a := l.Addr().(*net.TCPAddr)
		if !a.IP.IsLoopback() || a.Port != h.srv.Port() {
			t.Errorf("listens on %s", a)
		}
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		ip := a.(*net.IPNet).IP
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		nc, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), strconv.Itoa(h.srv.Port())), time.Second)
		if err == nil {
			_ = nc.Close()
			t.Errorf("it answers on %s", ip)
		}
	}
	if fromThisComputer(strangerConn{}) {
		t.Error("a connection from elsewhere is let in")
	}
}

type strangerConn struct{ net.Conn }

func (strangerConn) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 1} }

func TestItComesBackOnItsPort(t *testing.T) {
	h := newHarness(t)
	port := h.srv.Port()
	if _, err := listenLoopback(port); err == nil {
		t.Fatal("two servers on one port")
	}
	_ = h.srv.Close()
	again := newHarness(t, func(c *Config, _ *memShare) { c.Port = port })
	if again.srv.Port() != port {
		t.Errorf("port %d, had %d", again.srv.Port(), port)
	}
}

func TestAnAccountIsRequired(t *testing.T) {
	for _, c := range []Config{
		{},
		{Username: "a"},
		{Username: "a", Password: "short"},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("accepted %q without what it needs", c.Username)
		}
	}
	u1, p1 := NewCredentials()
	u2, p2 := NewCredentials()
	if u1 == u2 || p1 == p2 || len(p1) < 40 {
		t.Error("credentials must be new each time")
	}
}

func TestOnlyTheAccountGetsIn(t *testing.T) {
	h := newHarness(t)
	for _, c := range [][2]string{
		{testUserName, "wrong"}, {testUserName, ""}, {"somebody", testPassword},
		{"Guest", ""}, {"guest", testPassword}, {"", ""}, {"", testPassword},
	} {
		if s, _, err := h.dialSMB(c[0], c[1]); err == nil {
			_ = s.Logoff()
			t.Errorf("%q got in", c[0])
		}
	}
	if s, _, err := h.dialSMB(strings.ToUpper(testUserName), testPassword); err != nil {
		t.Errorf("the account itself: %v", err)
	} else {
		_ = s.Logoff()
	}
}

func TestThreeWrongPasswordsEndTheConnection(t *testing.T) {
	h := newHarness(t)
	c := smbtest.Dial(t, h.addr)
	for i := 0; i < maxLoginTries; i++ {
		c.Session = 0
		c.WriteFrame(c.Message(wire.CmdSessionSetup, smbtest.SessionSetupRequest(auth.TestNegotiateMessage()), 0))
		r := smbtest.ParseReplies(t, c.ReadFrame())[0]
		msg, _ := auth.TestAuthenticateMessage(testUserName, "wrong", r.Body[8:])
		c.Session = r.Header.SessionID
		c.WriteFrame(c.Message(wire.CmdSessionSetup, smbtest.SessionSetupRequest(msg), 0))
		if i < maxLoginTries-1 {
			if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusLogonFailure {
				t.Fatalf("try %d: %x", i, st)
			}
		}
	}
	if !ended(c.Conn) {
		t.Error("the connection goes on")
	}
}

// Everything but 3.1.1 is refused, and SMB1 is not even answered unless it asks
// for SMB2.
func TestOldDialectsAreRefused(t *testing.T) {
	h := newHarness(t)
	for _, dialects := range [][]uint16{{0x0202}, {0x0210}, {0x0300}, {0x0302}, {0x0202, 0x0210, 0x0300, 0x0302}, {0x02FF}} {
		nc, err := net.Dial("tcp", h.addr)
		if err != nil {
			t.Fatal(err)
		}
		c := &smbtest.Client{T: t, Conn: nc}
		c.WriteFrame(c.Message(wire.CmdNegotiate, smbtest.NegotiateRequest(wire.SigningAESGMAC, dialects...), 0))
		if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusNotSupported {
			t.Errorf("%x: status %x", dialects, st)
		}
		_ = nc.Close()
	}
	for what, frame := range map[string][]byte{
		"a NEGOTIATE without SMB2": smbtest.AskInSMB1("NT LM 0.12", "SMB 2.002", "PC NETWORK PROGRAM 1.0"),
		"another command":          append([]byte("\xffSMB\x73"), smbtest.AskInSMB1("NT LM 0.12", "SMB 2.???")[5:]...),
	} {
		if c := dialOnly(t, h.addr); !endsAfter(c, frame) {
			t.Errorf("%s of SMB1 is answered", what)
		}
	}
}

func dialOnly(t *testing.T, addr string) *smbtest.Client {
	t.Helper()
	nc, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	return &smbtest.Client{T: t, Conn: nc}
}

func endsAfter(c *smbtest.Client, frame []byte) bool {
	c.WriteFrame(frame)
	return ended(c.Conn)
}

// Windows opens a connection to another port than 445 in SMB1, and has to be
// told to go on in SMB2.
func TestAClientThatAsksInSMB1FirstLogsIn(t *testing.T) {
	h := newHarness(t)
	h.share.put("a.txt", "content")
	ask := smbtest.AskInSMB1("NT LM 0.12", "SMB 2.002", "SMB 2.???")

	c := dialOnly(t, h.addr)
	c.WriteFrame(ask)
	r := smbtest.ParseReplies(t, c.ReadFrame())[0]
	if d := binary.LittleEndian.Uint16(r.Body[4:]); r.Header.Status != 0 || r.Header.MessageID != 0 || r.Header.Credits != 1 || d != wire.DialectAskAgain {
		t.Fatalf("status %x, message %d, credits %d, dialect %x", r.Header.Status, r.Header.MessageID, r.Header.Credits, d)
	}
	c.MessageID = 1
	c.Negotiate()
	c.LogIn(h.share.name, testUserName, testPassword)
	if id, st := c.Create("a.txt", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}); st != 0 {
		t.Errorf("open: %x", st)
	} else if st := c.Close(id); st != 0 {
		t.Errorf("close: %x", st)
	}

	// It is no way around 3.1.1, and it is asked once
	c = dialOnly(t, h.addr)
	c.WriteFrame(ask)
	c.ReadFrame()
	c.MessageID = 1
	c.WriteFrame(c.Message(wire.CmdNegotiate, smbtest.NegotiateRequest(wire.SigningAESGMAC, 0x0202, 0x0210), 0))
	if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusNotSupported {
		t.Errorf("an old dialect after it: %x", st)
	}
	c = dialOnly(t, h.addr)
	c.WriteFrame(ask)
	c.ReadFrame()
	if !endsAfter(c, ask) {
		t.Error("asked twice, and answered twice")
	}
	if c = smbtest.Dial(t, h.addr); !endsAfter(c, ask) {
		t.Error("asked in SMB1 after SMB2, and answered")
	}
}

// ⚠ A signing algorithm nobody asked for is not picked: the client would check
// the signatures of another one, or none.
func TestSigningMustBeCommon(t *testing.T) {
	h := newHarness(t)
	for algorithm, want := range map[uint16]uint32{0: wire.StatusNotSupported, 1: 0, 2: 0, 9: wire.StatusNotSupported} {
		nc, err := net.Dial("tcp", h.addr)
		if err != nil {
			t.Fatal(err)
		}
		c := &smbtest.Client{T: t, Conn: nc}
		c.WriteFrame(c.Message(wire.CmdNegotiate, smbtest.NegotiateRequest(algorithm, wire.Dialect311), 0))
		if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != want {
			t.Errorf("algorithm %d: %x, want %x", algorithm, st, want)
		}
		_ = nc.Close()
	}
}

func TestNothingRunsBeforeTheLogin(t *testing.T) {
	h := newHarness(t)
	h.share.put("a.txt", "secret")
	for cmd := uint16(wire.CmdLogoff); cmd <= wire.CmdOplockBreak; cmd++ {
		if cmd == wire.CmdSessionSetup || cmd == wire.CmdCancel {
			continue
		}
		c := smbtest.Dial(t, h.addr)
		c.Tree = 1
		c.WriteFrame(c.Message(cmd, smbtest.CreateBody("a.txt", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}), 0))
		if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusUserSessionDeleted {
			t.Errorf("command %d: %x", cmd, st)
		}

		// In the middle of a login neither
		c.WriteFrame(c.Message(wire.CmdSessionSetup, smbtest.SessionSetupRequest(auth.TestNegotiateMessage()), 0))
		c.Session = smbtest.ParseReplies(t, c.ReadFrame())[0].Header.SessionID
		c.WriteFrame(c.Message(cmd, smbtest.CreateBody("a.txt", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}), 0))
		if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusUserSessionDeleted {
			t.Errorf("command %d during the login: %x", cmd, st)
		}
		_ = c.Conn.Close()
	}
	if h.share.touched != nil {
		t.Errorf("the folder was asked for %q", h.share.touched)
	}
}

func TestUnsignedAndChangedRequestsEndTheConnection(t *testing.T) {
	echo := []byte{4, 0, 0, 0}
	cases := map[string]func(c *smbtest.Client) []byte{
		"unsigned": func(c *smbtest.Client) []byte { return c.Message(wire.CmdEcho, echo, 0) },
		"flag without a signature": func(c *smbtest.Client) []byte {
			return c.Message(wire.CmdEcho, echo, wire.FlagSigned)
		},
		"changed after signing": func(c *smbtest.Client) []byte {
			m := c.Message(wire.CmdEcho, echo, 0)
			c.Signer.Sign(m)
			m[wire.HeaderSize+2]++
			return m
		},
		"another key": func(c *smbtest.Client) []byte {
			m := c.Message(wire.CmdEcho, echo, 0)
			s, _ := crypt.NewSigner(wire.SigningAESGMAC, make([]byte, 16))
			s.Sign(m)
			return m
		},
		"sent twice": func(c *smbtest.Client) []byte {
			m := c.Message(wire.CmdEcho, echo, 0)
			c.Signer.Sign(m)
			c.WriteFrame(m)
			c.ReadFrame()
			return m
		},
		"unsigned cancel": func(c *smbtest.Client) []byte { return c.Message(wire.CmdCancel, echo, 0) },
	}
	for name, make := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			c := login(t, h)
			c.WriteFrame(make(c))
			if !ended(c.Conn) {
				t.Error("the connection goes on")
			}
		})
	}
}

// ⚠⚠ U+F029 stands for a dot at the end of a name and U+F026 for a backslash.
// Checked before they are mapped back, two of the first are "..".
func TestNamesDoNotLeaveTheFolder(t *testing.T) {
	bad := []string{
		"..", `..\x`, `a\..\..\x`, `a\..`, ".", `a\.\b`,
		"\uf029\uf029", "\uf029\uf029\\etc", "a\\\uf029\uf029\\\uf029\uf029\\x", ".\uf029", "\uf029.", "\uf029",
		"\uf026\uf026x", "a\uf026..\uf026b", "a/../b", "/etc", "a/b", "a\x00b",
		"a:..", "a:\uf029\uf029", `C:\x`, "a:b:$INDEX_ALLOCATION", `a\\b`,
		strings.Repeat("a", 256), strings.Repeat(`a\`, 40000) + "a",
	}
	for _, name := range bad {
		if p, stream, st := parsePathStream(name); st == wire.StatusOK {
			t.Errorf("%.40q is taken as %q, stream %q", name, p, stream)
		}
	}
	h := newHarness(t)
	h.share.put("a", "x")
	c := login(t, h)
	for _, name := range bad {
		if len(name) > 1000 {
			continue
		}
		for _, d := range []uint32{wire.DispositionOpen, wire.DispositionOpenIf} {
			if _, st := c.Create(name, smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: d}); st == 0 {
				t.Errorf("%q opens", name)
			}
		}
	}
	id, st := c.Create("a", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen})
	if st != 0 {
		t.Fatalf("a: %x", st)
	}
	for _, name := range bad {
		if len(name) > 1000 {
			continue
		}
		if r := c.Call(wire.CmdSetInfo, smbtest.SetInfoBody(id, wire.FileRenameInformation, smbtest.RenameData(name, false))); r.Header.Status == 0 {
			t.Errorf("renamed to %q", name)
		}
	}
	for _, p := range h.share.touched {
		for _, part := range strings.Split(p, "/") {
			if part == ".." || part == "." || strings.ContainsAny(part, "\\\x00") {
				t.Errorf("the folder was asked for %q", p)
			}
		}
	}
	for name, want := range map[string]string{`a\b.txt`: "a/b.txt", `a\`: "a", "": "", "note\uf022x": "note:x", "x\uf029": "x.", "x::$DATA": "x"} {
		if p, stream, st := parsePathStream(name); st != 0 || stream != "" || p != want {
			t.Errorf("%q: %q %q %x", name, p, stream, st)
		}
	}
}

// ⚠ An offset past the end of a signed number is negative once it is one.
func TestImpossibleOffsetsAreRefused(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "content")
	h.share.readAt = func(off int64) {
		if off < 0 {
			t.Errorf("read at %d", off)
		}
	}
	c := login(t, h)
	id, _ := c.Create("a", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen})
	for _, off := range []uint64{1 << 63, ^uint64(0), 1<<63 - 1, 1<<63 - 4} {
		if st := c.Call(wire.CmdRead, smbtest.ReadBody(id, off, 16)).Header.Status; st != wire.StatusInvalidParameter {
			t.Errorf("read at %x: %x", off, st)
		}
		if st := c.Call(wire.CmdWrite, smbtest.WriteBody(id, off, make([]byte, 16))).Header.Status; st != wire.StatusInvalidParameter {
			t.Errorf("write at %x: %x", off, st)
		}
	}
	size := make([]byte, 8)
	binary.LittleEndian.PutUint64(size, 1<<63)
	if st := c.Call(wire.CmdSetInfo, smbtest.SetInfoBody(id, wire.FileEndOfFileInformation, size)).Header.Status; st != wire.StatusInvalidParameter {
		t.Errorf("size: %x", st)
	}
	if got, _ := h.share.get("a"); got != "content" {
		t.Errorf("the file is %q", got)
	}
}

func TestReadsAreBounded(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "content")
	c := login(t, h)
	id, _ := c.Create("a", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen})
	for _, n := range []uint32{65537, maxTransact, maxTransact + 1, 1 << 31, ^uint32(0)} {
		if st := c.Call(wire.CmdRead, smbtest.ReadBody(id, 0, n)).Header.Status; st != wire.StatusInvalidParameter {
			t.Errorf("%d bytes for one credit: %x", n, st)
		}
	}
}

// A bug in one request must not take the process, and every other drive, along.
func TestAPanicEndsTheConnectionOnly(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "content")
	var once atomic.Bool
	h.share.readAt = func(int64) {
		if once.CompareAndSwap(false, true) {
			panic("name of a file")
		}
	}
	c := login(t, h)
	id, _ := c.Create("a", smbtest.Opts{Access: wire.FileReadData, Share: shareAll, Disposition: wire.DispositionOpen})
	m := c.Message(wire.CmdRead, smbtest.ReadBody(id, 0, 4), 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	if !ended(c.Conn) {
		t.Error("the connection goes on")
	}
	if got, err := h.mount(t).ReadFile("a"); err != nil || string(got) != "content" {
		t.Errorf("the next client: %q %v", got, err)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "could not be handled") || strings.Contains(logs, "name of a file") {
		t.Errorf("log: %s", logs)
	}
}

func TestAStrangerIsShownTheDoor(t *testing.T) {
	h := newHarness(t, func(c *Config, _ *memShare) { c.LoginTimeout = 300 * time.Millisecond })
	silent, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	// One that keeps talking gets no more time
	talker := smbtest.Dial(t, h.addr)
	time.Sleep(200 * time.Millisecond)
	talker.WriteFrame(talker.Message(wire.CmdEcho, []byte{4, 0, 0, 0}, 0))
	talker.ReadFrame()
	began := time.Now()
	if !ended(silent) || !ended(talker.Conn) || time.Since(began) > 2*time.Second {
		t.Error("it may stay")
	}
	// Who has logged in may be quiet for longer
	c := login(t, h)
	time.Sleep(500 * time.Millisecond)
	if st := c.Call(wire.CmdEcho, []byte{4, 0, 0, 0}).Header.Status; st != 0 {
		t.Errorf("echo: %x", st)
	}
}

func TestFramesAreBounded(t *testing.T) {
	h := newHarness(t)
	for name, head := range map[string][]byte{
		"large before the login": {0, 0, 0x40, 1},
		"the largest":            {0, 0xFF, 0xFF, 0xFF},
		"empty":                  {0, 0, 0, 0},
		"short":                  {0, 0, 0, 63},
		"not a message":          {0x81, 0, 0, 72},
	} {
		c := smbtest.Dial(t, h.addr)
		if _, err := c.Conn.Write(head); err != nil {
			t.Fatal(err)
		}
		if !ended(c.Conn) {
			t.Errorf("%s: the connection goes on", name)
		}
	}
	c := login(t, h)
	_, _ = c.Conn.Write([]byte{0, 0xFF, 0xFF, 0xFF})
	if !ended(c.Conn) {
		t.Error("after the login: the connection goes on")
	}
}

// ⚠ Strangers cannot take the places of the drive's own client.
func TestStrangersDoNotKeepTheClientOut(t *testing.T) {
	h := newHarness(t)
	mine := login(t, h)
	conns := []net.Conn{}
	for i := 0; i < 200; i++ {
		nc, err := net.Dial("tcp", h.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		conns = append(conns, nc)
	}
	if !ended(conns[0]) {
		t.Error("the oldest stranger stays")
	}
	eventually(t, "the strangers go", func() bool {
		h.srv.mu.Lock()
		defer h.srv.mu.Unlock()
		return len(h.srv.conns) <= maxStrangers+1
	})
	if st := mine.Call(wire.CmdEcho, []byte{4, 0, 0, 0}).Header.Status; st != 0 {
		t.Errorf("the client's own connection: %x", st)
	}
	login(t, h)
}

func TestSessionsTreesAndFilesAreBounded(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "x")
	c := login(t, h)
	var st uint32
	for i := 0; i < maxTrees+1; i++ {
		st = c.Connect(`\\localhost\data`).Header.Status
	}
	if st != wire.StatusInsufficientResources {
		t.Errorf("trees: %x", st)
	}
	signer, session := c.Signer, c.Session
	c.Signer = nil
	for i := 0; i < maxSessions+1; i++ {
		c.Session = 0
		st = c.Call(wire.CmdSessionSetup, smbtest.SessionSetupRequest(auth.TestNegotiateMessage())).Header.Status
	}
	if st != wire.StatusInsufficientResources {
		t.Errorf("sessions: %x", st)
	}
	c.Signer, c.Session = signer, session
	h.srv.opens.Store(maxOpens)
	if _, st := c.Create("a", smbtest.Opts{Access: wire.FileReadData, Share: shareAll, Disposition: wire.DispositionOpen}); st != wire.StatusInsufficientResources {
		t.Errorf("files: %x", st)
	}
	h.srv.opens.Store(0)
	if _, st := c.Create("a", smbtest.Opts{Access: wire.FileReadData, Disposition: wire.DispositionOpen}); st != 0 {
		t.Errorf("the refused one is still open: %x", st)
	}
}

func TestPendingRequestsAreBounded(t *testing.T) {
	h := newHarness(t)
	c := login(t, h)
	dir, _ := c.Create("", smbtest.Opts{Access: wire.FileReadData, Share: shareAll, Disposition: wire.DispositionOpen})
	var last uint32
	for i := 0; i < maxPending+1; i++ {
		m := c.Message(wire.CmdChangeNotify, smbtest.NotifyBody(dir), 0)
		c.Signer.Sign(m)
		c.WriteFrame(m)
		last = smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status
		if i < maxPending && last != wire.StatusPending {
			t.Fatalf("watch %d: %x", i, last)
		}
	}
	if last != wire.StatusInsufficientResources {
		t.Errorf("one too many: %x", last)
	}
}

// ⚠ Neither the log nor an error may name a file or an account: the names in an
// encrypted folder are secrets, and Windows offers the signed-in user's name to
// a server unasked.
func TestTheLogNamesNobody(t *testing.T) {
	h := newHarness(t)
	h.share.put("payroll.xlsx", "x")
	if _, _, err := h.dialSMB("CORP-alice", "hunter2-hunter2"); err == nil {
		t.Fatal("got in")
	}
	c := login(t, h)
	c.Create("payroll.xlsx", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen})
	c.WriteFrame(c.Message(wire.CmdEcho, []byte{4, 0, 0, 0}, 0))
	ended(c.Conn)
	_ = h.srv.Close()
	logs := h.logs.String()
	if !strings.Contains(logs, "A login was refused") {
		t.Errorf("nothing about the login: %q", logs)
	}
	for _, secret := range []string{"alice", "hunter2", "payroll", testUserName, testPassword} {
		if strings.Contains(strings.ToLower(logs), strings.ToLower(secret)) {
			t.Errorf("the log has %q: %s", secret, logs)
		}
	}
}

// What a client sends before its login is read by the parsers, so nothing it
// can send may do more than end its connection.
func FuzzBeforeTheLogin(f *testing.F) {
	h := newHarness(f)
	neg := (&smbtest.Client{}).Message(wire.CmdNegotiate, smbtest.NegotiateRequest(wire.SigningAESGMAC, wire.Dialect311), 0)
	setup := &smbtest.Client{MessageID: 1}
	f.Add(neg, setup.Message(wire.CmdSessionSetup, smbtest.SessionSetupRequest(auth.TestNegotiateMessage()), 0))
	f.Add(neg, neg)
	f.Add([]byte{0xFF, 'S', 'M', 'B'}, []byte{})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		mine, theirs := net.Pipe()
		c := newConn(h.srv, theirs)
		done := make(chan struct{})
		go func() { defer close(done); c.serve() }()
		go func() { _, _ = io.Copy(io.Discard, mine) }()
		for _, msg := range [][]byte{a, b} {
			if len(msg) > maxPreloginSize {
				msg = msg[:maxPreloginSize]
			}
			head := make([]byte, 4)
			putFrameSize(head, len(msg))
			_ = mine.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := mine.Write(append(head, msg...)); err != nil {
				break
			}
		}
		_ = mine.Close()
		<-done
		if c.known.Load() {
			t.Fatal("it is in")
		}
		if logs := h.logs.String(); strings.Contains(logs, "could not be handled") {
			t.Fatal(logs)
		}
	})
}

// And what it sends afterwards, signed.
func FuzzAfterTheLogin(f *testing.F) {
	file := smbtest.CreateBody("a", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpenIf})
	var prev wire.FileID
	for i := range prev {
		prev[i] = 0xFF
	}
	f.Add(uint16(wire.CmdCreate), file, uint16(wire.CmdRead), smbtest.ReadBody(prev, 0, 10))
	f.Add(uint16(wire.CmdCreate), file, uint16(wire.CmdWrite), smbtest.WriteBody(prev, 0, []byte("abc")))
	f.Add(uint16(wire.CmdCreate), file, uint16(wire.CmdLock), smbtest.LockBody(prev, 0, 10, wire.LockExclusive|wire.LockFailImmediately))
	f.Add(uint16(wire.CmdCreate), file, uint16(wire.CmdSetInfo), smbtest.SetInfoBody(prev, wire.FileRenameInformation, smbtest.RenameData("b", true)))
	f.Add(uint16(wire.CmdCreate), file, uint16(wire.CmdQueryInfo), smbtest.QueryInfoBody(prev, wire.InfoFile, wire.FileAllInformation, 0))
	f.Add(uint16(wire.CmdCreate), smbtest.CreateBody("", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}), uint16(wire.CmdQueryDirectory), smbtest.QueryDirBody(prev, wire.FileIdBothDirectoryInformation, 0, "*"))
	f.Add(uint16(wire.CmdCreate), smbtest.CreateBody("", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}), uint16(wire.CmdChangeNotify), smbtest.NotifyBody(prev))
	f.Add(uint16(wire.CmdIoctl), make([]byte, 57), uint16(wire.CmdClose), smbtest.CloseBody(prev))
	h := newHarness(f)
	h.share.put("a", "content")
	f.Fuzz(func(t *testing.T, cmd1 uint16, body1 []byte, cmd2 uint16, body2 []byte) {
		s := &session{id: 1, valid: true, trees: map[uint32]*tree{}, opens: map[wire.FileID]*open{}, nextTree: 3}
		s.trees[1] = &tree{id: 1, share: h.drive}
		s.trees[2] = &tree{id: 2}
		s.signer, _ = crypt.NewSigner(wire.SigningAESGMAC, make([]byte, 16))
		mine, theirs := net.Pipe()
		c := newConn(h.srv, theirs)
		c.negotiated = true
		c.known.Store(true)
		c.sessions[1] = s
		done := make(chan struct{})
		go func() { defer close(done); c.serve() }()
		go func() { _, _ = io.Copy(io.Discard, mine) }()

		// The two in one compound, the second about the file of the first
		raw := &smbtest.Client{Session: 1, Tree: 1 + uint32(cmd1>>15)}
		first := raw.Message(cmd1%20, body1, 0)
		for len(first)%8 != 0 {
			first = append(first, 0)
		}
		binary.LittleEndian.PutUint32(first[20:], uint32(len(first)))
		second := raw.Message(cmd2%20, body2, wire.FlagRelated)
		// Every message may be signed, but its credits are its own
		if len(first)+len(second) > maxFrameSize {
			return
		}
		c.window.high = 10
		s.signer.Sign(first)
		s.signer.Sign(second)
		frame := make([]byte, 4)
		putFrameSize(frame, len(first)+len(second))
		_ = mine.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = mine.Write(append(append(frame, first...), second...))
		_ = mine.Close()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("it does not end")
		}
		if n := h.srv.opens.Load(); n != 0 {
			t.Fatalf("%d files still open", n)
		}
		if logs := h.logs.String(); strings.Contains(logs, "could not be") {
			t.Fatal(logs)
		}
	})
}

func FuzzNames(f *testing.F) {
	for _, s := range []string{`a\b`, "\uf029\uf029", "a:b:$DATA", "..", "\uf026"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		p, stream, st := parsePathStream(name)
		if st != wire.StatusOK || p == "" {
			return
		}
		for _, part := range append(strings.Split(p, "/"), stream+"x") {
			if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "/\\\x00") {
				t.Fatalf("%q became %q, stream %q", name, p, stream)
			}
		}
	})
}

// slowMatch says the same as matchPattern, one possibility after the other.
func slowMatch(p, n []rune, lastDot, at int) bool {
	if len(p) == 0 {
		return at == len(n)
	}
	rest := p[1:]
	switch p[0] {
	case '*', '<':
		end := len(n)
		if p[0] == '<' && at <= lastDot {
			end = lastDot + 1
		}
		for i := at; i <= end; i++ {
			if slowMatch(rest, n, lastDot, i) {
				return true
			}
		}
		return false
	case '>':
		if at == len(n) || n[at] == '.' {
			return slowMatch(rest, n, lastDot, at)
		}
	case '"':
		if at == len(n) {
			return slowMatch(rest, n, lastDot, at)
		}
		if n[at] != '.' {
			return false
		}
	case '?':
		if at == len(n) {
			return false
		}
	default:
		if at == len(n) || n[at] != p[0] {
			return false
		}
	}
	return slowMatch(rest, n, lastDot, at+1)
}

func FuzzPattern(f *testing.F) {
	f.Add("*.TXT", "A.TXT")
	f.Add(`<"T>>`, "A.B.TX")
	f.Fuzz(func(t *testing.T, pattern, name string) {
		pattern, name = strings.ToUpper(pattern), strings.ToUpper(name)
		if len(pattern) > 10 || len(name) > 12 || pattern == "" || pattern == "*.*" ||
			strings.ToUpper(pattern) != pattern || strings.ToUpper(name) != name {
			return
		}
		n := []rune(name)
		lastDot := -1
		for i, r := range n {
			if r == '.' {
				lastDot = i
			}
		}
		if got, want := matchPattern(pattern, name), slowMatch([]rune(pattern), n, lastDot, 0); got != want {
			t.Fatalf("%q on %q: %v", pattern, name, got)
		}
	})
}

// ⚠ Thirty stars against a name they nearly match took longer than anybody
// waits, on every file of the folder.
func TestAPatternOfStarsIsQuick(t *testing.T) {
	began := time.Now()
	if matchPattern(strings.Repeat("*A", 100)+"B", strings.Repeat("A", 255)) {
		t.Error("it does not match")
	}
	if d := time.Since(began); d > time.Second {
		t.Errorf("it took %s", d)
	}
}
