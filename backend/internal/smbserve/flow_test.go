package smbserve

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
	"github.com/brf-tech/filex/backend/internal/smbserve/smbtest"
)

// A client this package did not write does what a file manager does.
func TestADriveWithAnotherClient(t *testing.T) {
	h := newHarness(t)
	h.share.put("Read Me.txt", "hello")
	fs := h.mount(t)

	big := bytes.Repeat([]byte("0123456789abcdef"), 300_000)
	if err := fs.WriteFile("big.bin", big, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := fs.ReadFile("big.bin"); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("read back %d bytes, %v", len(got), err)
	}
	if got, err := fs.ReadFile("read me.TXT"); err != nil || string(got) != "hello" {
		t.Errorf("in another case: %q %v", got, err)
	}
	if err := fs.Mkdir("Folder", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.Rename("big.bin", `Folder\moved.bin`); err != nil {
		t.Fatal(err)
	}
	if err := fs.Remove("Folder"); err == nil {
		t.Error("a folder with something in it was deleted")
	}
	list, err := fs.ReadDir("")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, i := range list {
		names = append(names, i.Name())
	}
	sort.Strings(names)
	if got := strings.Join(names, ","); got != "Folder,Read Me.txt" {
		t.Errorf("listing: %s", got)
	}
	if err := fs.Truncate(`Folder\moved.bin`, 5); err != nil {
		t.Error(err)
	}
	if info, err := fs.Stat(`Folder\moved.bin`); err != nil || info.Size() != 5 {
		t.Errorf("stat: %+v %v", info, err)
	}
	if err := fs.Remove(`Folder\moved.bin`); err != nil {
		t.Error(err)
	}
	if err := fs.Remove("Folder"); err != nil {
		t.Error(err)
	}
	if _, err := fs.Stat("Folder"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after the delete: %v", err)
	}
	if u, err := fs.Statfs(""); err != nil || u.TotalBlockCount() == 0 {
		t.Errorf("space: %v", err)
	}
}

func TestSharesAreListed(t *testing.T) {
	h := newHarness(t)
	s, _, err := h.dialSMB(testUserName, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Logoff()
	names, err := s.ListSharenames()
	if err != nil || strings.Join(names, ",") != "data,IPC$" {
		t.Errorf("%q %v", names, err)
	}
	if _, err := s.Mount("other"); err == nil {
		t.Error("a share that is not there")
	}
}

func TestAReadOnlyFolder(t *testing.T) {
	h := newHarness(t, func(_ *Config, m *memShare) { m.readOnly = true })
	h.share.put("a", "x")
	fs := h.mount(t)
	if got, err := fs.ReadFile("a"); err != nil || string(got) != "x" {
		t.Errorf("read: %q %v", got, err)
	}
	if err := fs.WriteFile("b", nil, 0o644); err == nil {
		t.Error("created")
	}
	if err := fs.Remove("a"); err == nil {
		t.Error("deleted")
	}
	if err := fs.Rename("a", "b"); err == nil {
		t.Error("renamed")
	}
	if len(h.share.calls) > 0 && strings.Contains(h.share.logged(), "re") {
		t.Errorf("the folder was asked: %s", h.share.logged())
	}
}

func TestErrorsKeepTheirMeaning(t *testing.T) {
	for err, want := range map[error]uint32{
		nil: 0, os.ErrNotExist: wire.StatusObjectNameNotFound, os.ErrPermission: wire.StatusAccessDenied,
		ErrInUse: wire.StatusSharingViolation, ErrNoSpace: wire.StatusDiskFull, ErrTooLarge: wire.StatusFileTooLarge,
		ErrBadName: wire.StatusObjectNameInvalid, ErrStale: wire.StatusFileInvalid, ErrNotEmpty: wire.StatusDirectoryNotEmpty,
		ErrReadOnly: wire.StatusMediaWriteProtected, os.ErrExist: wire.StatusObjectNameCollision, io.ErrClosedPipe: wire.StatusUnsuccessful,
	} {
		if got := statusOf(err); got != want {
			t.Errorf("%v: %x, want %x", err, got, want)
		}
	}
}

// ⚠ The client is told when the upload at the end fails.
func TestAFailedSaveIsTheAnswerToClose(t *testing.T) {
	h := newHarness(t)
	h.share.onClose = func(string) error { return ErrNoSpace }
	c := login(t, h)
	id, _ := c.Create("a", smbtest.Opts{Access: readWrite, Disposition: wire.DispositionCreate})
	c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("abc")))
	if st := c.Close(id); st != wire.StatusDiskFull {
		t.Errorf("close: %x", st)
	}
	h.share.onClose = nil
	if _, st := c.Create("a", smbtest.Opts{Access: readWrite, Disposition: wire.DispositionOpen}); st != 0 {
		t.Errorf("the handle is still there: %x", st)
	}
}

// ⚠ A client gives up on a request it hears nothing of. A long upload is
// answered twice: it is being worked on, and it is done.
func TestALongCloseIsAnsweredAtOnce(t *testing.T) {
	h := newHarness(t, func(c *Config, _ *memShare) { c.PendingAfter = 50 * time.Millisecond })
	release := make(chan struct{})
	h.share.onClose = func(string) error { <-release; return nil }
	c := login(t, h)

	// CREATE, WRITE and CLOSE in one, as Windows sends them
	var prev wire.FileID
	for i := range prev {
		prev[i] = 0xFF
	}
	msgs := [][]byte{
		c.Message(wire.CmdCreate, smbtest.CreateBody("a", smbtest.Opts{Access: readWrite, Disposition: wire.DispositionCreate}), 0),
		c.Message(wire.CmdWrite, smbtest.WriteBody(prev, 0, []byte("abc")), wire.FlagRelated),
		c.Message(wire.CmdClose, smbtest.CloseBody(prev), wire.FlagRelated),
	}
	frame := []byte{}
	for i, m := range msgs {
		if i < len(msgs)-1 {
			for len(m)%8 != 0 {
				m = append(m, 0)
			}
			binary.LittleEndian.PutUint32(m[20:], uint32(len(m)))
		}
		c.Signer.Sign(m)
		frame = append(frame, m...)
	}
	c.WriteFrame(frame)
	replies := smbtest.ParseReplies(t, c.ReadFrame())
	if len(replies) != 2 {
		t.Errorf("%d answers in the first frame: macOS takes no pending one there", len(replies))
	}
	replies = append(replies, smbtest.ParseReplies(t, c.ReadFrame())...)
	if len(replies) != 3 || replies[0].Header.Status != 0 || replies[1].Header.Status != 0 || replies[2].Header.Status != wire.StatusPending {
		t.Fatalf("replies: %+v", replies)
	}
	if replies[2].Header.Flags&wire.FlagAsync == 0 || replies[2].Header.AsyncID == 0 {
		t.Error("it cannot be told which one is done")
	}
	// The connection is free meanwhile
	if st := c.Call(wire.CmdEcho, []byte{4, 0, 0, 0}).Header.Status; st != 0 {
		t.Errorf("echo: %x", st)
	}
	close(release)
	last := smbtest.ParseReplies(t, c.ReadFrame())[0]
	c.Verify(last)
	if last.Header.Status != 0 || last.Header.Command != wire.CmdClose || last.Header.AsyncID != replies[2].Header.AsyncID {
		t.Errorf("the end: %+v", last.Header)
	}
}

func TestMoreLongRequestsThanPlaces(t *testing.T) {
	h := newHarness(t, func(c *Config, _ *memShare) { c.PendingAfter = time.Millisecond })
	var running, most atomic.Int64
	h.share.onOpen = func(string) error {
		if n := running.Add(1); n > most.Load() {
			most.Store(n)
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
		return nil
	}
	h.share.put("a", "x")
	c := login(t, h)
	for range 60 {
		c.Call(wire.CmdEcho, []byte{4, 0, 0, 0}) // Each brings more credits
	}
	const all = 200
	for range all {
		m := c.Message(wire.CmdCreate, smbtest.CreateBody("a", smbtest.Opts{Access: wire.FileReadData, Share: shareAll, Disposition: wire.DispositionOpen}), 0)
		c.Signer.Sign(m)
		c.WriteFrame(m)
	}
	pending := 0
	for done := 0; done < all; {
		r := smbtest.ParseReplies(t, c.ReadFrame())[0]
		c.Verify(r)
		switch r.Header.Status {
		case wire.StatusPending:
			pending++
		case 0:
			done++
		default:
			t.Fatalf("status %x", r.Header.Status)
		}
	}
	if pending == 0 {
		t.Error("nobody was told to wait")
	}
	if m := most.Load(); m > maxSlow+maxInFlight {
		t.Errorf("%d at once", m)
	}
}

// ⚠ The session may end while a file is being opened: it was entered after that,
// and nobody ever closed it.
func TestAFileOpenedForAGoneSessionIsClosed(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "x")
	opening, goOn := make(chan struct{}), make(chan struct{})
	h.share.onOpen = func(string) error { close(opening); <-goOn; return nil }
	c := login(t, h)
	m := c.Message(wire.CmdCreate, smbtest.CreateBody("a", smbtest.Opts{Access: wire.FileReadData, Disposition: wire.DispositionOpen}), 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	<-opening
	off := c.Message(wire.CmdLogoff, []byte{4, 0, 0, 0}, 0)
	c.Signer.Sign(off)
	c.WriteFrame(off)
	if r := smbtest.ParseReplies(t, c.ReadFrame())[0]; r.Header.Command != wire.CmdLogoff {
		t.Fatalf("command %d", r.Header.Command)
	}
	close(goOn)
	eventually(t, "the file is closed", func() bool { return strings.Contains(h.share.logged(), "close a") })
	if n := h.srv.opens.Load(); n != 0 {
		t.Errorf("%d files open", n)
	}
}

func TestALockThatWaitsEndsWithItsFile(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "x")
	c := login(t, h)
	open := smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}
	one, _ := c.Create("a", open)
	two, _ := c.Create("a", open)
	if st := c.Call(wire.CmdLock, smbtest.LockBody(one, 0, 10, wire.LockExclusive|wire.LockFailImmediately)).Header.Status; st != 0 {
		t.Fatalf("lock: %x", st)
	}
	m := c.Message(wire.CmdLock, smbtest.LockBody(two, 0, 10, wire.LockExclusive), 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusPending {
		t.Fatalf("the second lock: %x", st)
	}
	m = c.Message(wire.CmdClose, smbtest.CloseBody(two), 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	got := map[uint16]uint32{}
	for i := 0; i < 2; i++ {
		r := smbtest.ParseReplies(t, c.ReadFrame())[0]
		got[r.Header.Command] = r.Header.Status
	}
	if got[wire.CmdClose] != 0 || got[wire.CmdLock] != wire.StatusRangeNotLocked {
		t.Errorf("answers: %x", got)
	}
	c.Close(one)
	three, _ := c.Create("a", open)
	if st := c.Call(wire.CmdLock, smbtest.LockBody(three, 0, 10, wire.LockExclusive|wire.LockFailImmediately)).Header.Status; st != 0 {
		t.Errorf("somebody still has the lock: %x", st)
	}
}

// ⚠ Deleted first and closed then: closing is what uploads it.
func TestATemporaryFileIsDeletedBeforeItIsClosed(t *testing.T) {
	h := newHarness(t)
	c := login(t, h)
	id, st := c.Create("~tmp", smbtest.Opts{Access: readWrite, Disposition: wire.DispositionCreate, Options: wire.OptionDeleteOnCLS})
	if st != 0 {
		t.Fatalf("create: %x", st)
	}
	c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("abc")))
	if st := c.Close(id); st != 0 {
		t.Errorf("close: %x", st)
	}
	if got := h.share.logged(); got != "remove ~tmp,close ~tmp" {
		t.Errorf("order: %s", got)
	}
}

func TestTwoWhoMakeTheSameFile(t *testing.T) {
	h := newHarness(t)
	making, goOn := make(chan struct{}, 1), make(chan struct{})
	var first atomic.Bool
	h.share.onOpen = func(string) error {
		if first.CompareAndSwap(false, true) {
			making <- struct{}{}
			<-goOn
		}
		return nil
	}
	a, b := login(t, h), login(t, h)
	opts := smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionCreate}
	result := make(chan uint32, 1)
	go func() {
		_, st := a.Create("new", opts)
		result <- st
	}()
	<-making
	go func() { time.Sleep(50 * time.Millisecond); close(goOn) }()
	if _, st := b.Create("new", opts); st != wire.StatusObjectNameCollision {
		t.Errorf("the second: %x", st)
	}
	if st := <-result; st != 0 {
		t.Errorf("the first: %x", st)
	}
}

func leaseContext(key byte, state uint32) []byte {
	data := make([]byte, 32)
	data[0] = key
	binary.LittleEndian.PutUint32(data[16:], state)
	w := wire.NewWriter(56)
	w.U32(0)
	w.U16(16)
	w.U16(4)
	w.U16(0)
	w.U16(24)
	w.U32(32)
	w.Bytes([]byte("RqLs"))
	w.Zero(4)
	w.Bytes(data)
	return w.B
}

// createLeased opens a file and asks for a lease. It returns what was given.
func createLeased(c *smbtest.Client, name string, key byte, state uint32, o smbtest.Opts) (wire.FileID, uint32) {
	c.T.Helper()
	body := smbtest.CreateBody(name, o)
	body[3] = oplockLevelLease
	for (wire.HeaderSize+len(body))%8 != 0 {
		body = append(body, 0)
	}
	ctx := leaseContext(key, state)
	binary.LittleEndian.PutUint32(body[48:], uint32(wire.HeaderSize+len(body)))
	binary.LittleEndian.PutUint32(body[52:], uint32(len(ctx)))
	r := c.Call(wire.CmdCreate, append(body, ctx...))
	if r.Header.Status != 0 {
		c.T.Fatalf("create: %x", r.Header.Status)
	}
	var id wire.FileID
	copy(id[:], r.Body[64:80])
	if r.Body[2] != oplockLevelLease {
		return id, 0
	}
	return id, binary.LittleEndian.Uint32(r.Body[88+24+16:])
}

// leaseBreak reads a lease break. ⚠ It must not be followed by an answer.
func leaseBreak(c *smbtest.Client) (key byte, to uint32) {
	c.T.Helper()
	r := smbtest.ParseReplies(c.T, c.ReadFrame())[0]
	if r.Header.Command != wire.CmdOplockBreak || r.Header.MessageID != ^uint64(0) {
		c.T.Fatalf("command %d instead of a break", r.Header.Command)
	}
	if binary.LittleEndian.Uint32(r.Body[4:]) != 0 {
		c.T.Error("the break asks for an answer")
	}
	return r.Body[8], binary.LittleEndian.Uint32(r.Body[28:])
}

// ⚠ Read caching and nothing more, whatever is asked for: with write caching a
// saved document stays in the client's memory.
func TestReadCachingIsAllThereIs(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "one")
	c, other := login(t, h), login(t, h)
	open := smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}
	id, got := createLeased(c, "a", 7, 7, open)
	if got != leaseRead {
		t.Fatalf("given %x", got)
	}
	if _, got := createLeased(c, "a", 8, 6, open); got != 0 {
		t.Errorf("without read caching asked for: %x", got)
	}

	// Its own writes do not take it away
	c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("two")))

	theirs, _ := other.Create("a", open)
	other.Call(wire.CmdWrite, smbtest.WriteBody(theirs, 0, []byte("six")))
	if key, to := leaseBreak(c); key != 7 || to != 0 {
		t.Errorf("break of %d to %x", key, to)
	}
	// Once
	other.Call(wire.CmdWrite, smbtest.WriteBody(theirs, 0, []byte("ten")))
	if r := c.Call(wire.CmdRead, smbtest.ReadBody(id, 0, 3)); string(r.Body[16:]) != "ten" {
		t.Errorf("read %q", r.Body[16:])
	}
}

func TestAChangeElsewhereTakesReadCachingBack(t *testing.T) {
	h := newHarness(t)
	h.share.put("dir/a", "one")
	h.share.put("b", "one")
	_ = h.share.Mkdir("dir")
	c := login(t, h)
	open := smbtest.Opts{Access: wire.FileReadData | wire.FileReadAttributes, Share: shareAll, Disposition: wire.DispositionOpen}
	createLeased(c, `dir\a`, 1, 1, open)
	createLeased(c, "b", 2, 1, open)
	h.drive.Changed("dir")
	if key, _ := leaseBreak(c); key != 1 {
		t.Errorf("break of %d", key)
	}
	// Not told of, and found out at the next open
	h.share.put("b", "another")
	body := smbtest.CreateBody("b", open)
	_ = body
	m := c.Message(wire.CmdEcho, []byte{4, 0, 0, 0}, 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	if r := smbtest.ParseReplies(t, c.ReadFrame())[0]; r.Header.Command != wire.CmdEcho {
		t.Errorf("command %d", r.Header.Command)
	}
	other := login(t, h)
	if _, got := createLeased(other, "b", 3, 1, open); got != leaseRead {
		t.Errorf("a new one gets %x", got)
	}
}

func TestAWatchedFolder(t *testing.T) {
	h := newHarness(t)
	h.share.put("dir/a", "one")
	_ = h.share.Mkdir("dir")
	c := login(t, h)
	dir, _ := c.Create("dir", smbtest.Opts{Access: wire.FileReadData, Share: shareAll, Disposition: wire.DispositionOpen})
	watch := func() {
		t.Helper()
		m := c.Message(wire.CmdChangeNotify, smbtest.NotifyBody(dir), 0)
		c.Signer.Sign(m)
		c.WriteFrame(m)
		if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusPending {
			t.Fatalf("watch: %x", st)
		}
	}
	watch()
	other := login(t, h)
	id, _ := other.Create(`dir\new`, smbtest.Opts{Access: readWrite, Disposition: wire.DispositionCreate})
	r := smbtest.ParseReplies(t, c.ReadFrame())[0]
	c.Verify(r)
	if r.Header.Status != 0 || !bytes.Contains(r.Body, wire.EncodeUTF16("new")) {
		t.Errorf("a new file: %x %q", r.Header.Status, r.Body)
	}
	other.Close(id)
	for c.Call(wire.CmdChangeNotify, smbtest.NotifyBody(dir)).Header.Status == 0 {
		break
	}
	watch()
	h.drive.Changed("dir/a")
	if st := smbtest.ParseReplies(t, c.ReadFrame())[0].Header.Status; st != wire.StatusNotifyEnumDir {
		t.Errorf("a change elsewhere: %x", st)
	}
	watch()
	m := c.Message(wire.CmdClose, smbtest.CloseBody(dir), 0)
	c.Signer.Sign(m)
	c.WriteFrame(m)
	got := map[uint16]uint32{}
	for i := 0; i < 2; i++ {
		r := smbtest.ParseReplies(t, c.ReadFrame())[0]
		got[r.Header.Command] = r.Header.Status
	}
	if got[wire.CmdClose] != 0 || got[wire.CmdChangeNotify] != wire.StatusNotifyCleanup {
		t.Errorf("answers: %x", got)
	}
}

// ⚠ Streams are there while the file is open and gone afterwards, and never
// reach the folder.
func TestNamedStreamsStayInMemory(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "x")
	c := login(t, h)
	open := smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpenIf}
	base, _ := c.Create("a", open)
	id, st := c.Create("a:com.apple.FinderInfo:$DATA", open)
	if st != 0 {
		t.Fatalf("create: %x", st)
	}
	if st := c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("tag"))).Header.Status; st != 0 {
		t.Fatalf("write: %x", st)
	}
	c.Close(id)
	id, _ = c.Create("a:COM.apple.FinderInfo", open)
	if r := c.Call(wire.CmdRead, smbtest.ReadBody(id, 0, 10)); string(r.Body[16:]) != "tag" {
		t.Errorf("read %q", r.Body)
	}
	if st := c.Call(wire.CmdWrite, smbtest.WriteBody(id, maxStream, []byte("x"))).Header.Status; st != wire.StatusFileTooLarge {
		t.Errorf("a large one: %x", st)
	}
	r := c.Call(wire.CmdQueryInfo, smbtest.QueryInfoBody(base, wire.InfoFile, wire.FileStreamInformation, 0))
	if !bytes.Contains(r.Body, wire.EncodeUTF16(":com.apple.FinderInfo:$DATA")) {
		t.Errorf("streams: %q", r.Body)
	}
	c.Close(id)
	c.Close(base)
	if _, st := c.Create("a:com.apple.FinderInfo", smbtest.Opts{Access: readWrite, Share: shareAll, Disposition: wire.DispositionOpen}); st != wire.StatusObjectNameNotFound {
		t.Errorf("afterwards: %x", st)
	}
	h.drive.streams.mu.Lock()
	defer h.drive.streams.mu.Unlock()
	if h.drive.streams.bytes != 0 || len(h.drive.streams.files) != 0 {
		t.Errorf("left over: %d bytes, %d files", h.drive.streams.bytes, len(h.drive.streams.files))
	}
	if got, _ := h.share.get("a"); got != "x" {
		t.Errorf("the file is %q", got)
	}
}

func TestWindowsMustNotKeepFilesOffline(t *testing.T) {
	h := newHarness(t)
	c := login(t, h)
	if r := c.Connect(`\\localhost\data`); binary.LittleEndian.Uint32(r.Body[4:]) != 0x30 {
		t.Errorf("share flags %x", binary.LittleEndian.Uint32(r.Body[4:]))
	}
}

// Whoever opens with as much as there is has not begun to edit.
func TestAFileIsOpenedForWritingWhenItIsWritten(t *testing.T) {
	h := newHarness(t)
	h.share.put("a", "one")
	c := login(t, h)
	id, st := c.Create("a", smbtest.Opts{Access: wire.MaximumAllowed, Share: shareAll, Disposition: wire.DispositionOpen})
	if st != 0 {
		t.Fatalf("open: %x", st)
	}
	o := onlyOpen(t, h)
	if !o.lazy {
		t.Error("open for writing already")
	}
	if st := c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("two"))).Header.Status; st != 0 || o.lazy {
		t.Errorf("write: %x", st)
	}
	c.Close(id)
	if got, _ := h.share.get("a"); got != "two" || h.share.logged() != "close a,close a" {
		t.Errorf("%q, %s", got, h.share.logged())
	}
}

func onlyOpen(t *testing.T, h *harness) *open {
	t.Helper()
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	for c := range h.srv.conns {
		for _, s := range c.sessions {
			for _, o := range s.opens {
				return o
			}
		}
	}
	t.Fatal("nothing is open")
	return nil
}

func TestClosingTheServerSavesWhatIsOpen(t *testing.T) {
	h := newHarness(t)
	c := login(t, h)
	id, _ := c.Create("a", smbtest.Opts{Access: readWrite, Disposition: wire.DispositionCreate})
	c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("abc")))
	if err := h.srv.Close(); err != nil {
		t.Error(err)
	}
	if got := h.share.logged(); got != "close a" {
		t.Errorf("calls: %q", got)
	}
}

// Every drive of a process is a share of one server.
func TestSeveralDrives(t *testing.T) {
	h := newHarness(t)
	second := newMemShare()
	second.name = "Other Folder"
	h.share.put("a", "first")
	second.put("a", "second")
	v, err := h.srv.Add(second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.Add(second); !errors.Is(err, os.ErrExist) {
		t.Errorf("the same name twice: %v", err)
	}
	for _, name := range []string{"", "IPC$", `a\b`, "a/b", strings.Repeat("a", 81)} {
		bad := newMemShare()
		bad.name = name
		if _, err := h.srv.Add(bad); err == nil {
			t.Errorf("a share called %q", name)
		}
	}
	s, _, err := h.dialSMB(testUserName, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Logoff()
	fs, err := s.Mount("other folder")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := fs.ReadFile("a"); string(got) != "second" {
		t.Errorf("read %q", got)
	}
	f, err := fs.Create("open")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("abc"))
	v.Withdraw()
	if got, _ := second.get("open"); got != "abc" || !strings.Contains(second.logged(), "close open") {
		t.Errorf("not saved: %q, %s", got, second.logged())
	}
	if _, err := fs.ReadFile("a"); err == nil {
		t.Error("it is still served")
	}
	if _, err := s.Mount("Other Folder"); err == nil {
		t.Error("it can still be connected")
	}
	first, err := s.Mount("data")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := first.ReadFile("a"); string(got) != "first" {
		t.Errorf("the other drive: %q", got)
	}
}

// Another computer took the file away after this one looked: "open it, or make
// it" makes it.
func TestAFileThatWentAwayMeanwhileIsMade(t *testing.T) {
	for _, how := range []uint32{wire.DispositionOpenIf, wire.DispositionOverwriteIf, wire.DispositionSupersede} {
		h := newHarness(t)
		h.share.put("a", "one")
		h.share.onOpen = func(p string) error {
			h.share.mu.Lock()
			defer h.share.mu.Unlock()
			if f := h.share.files[p]; f != nil && string(f.data) == "one" {
				delete(h.share.files, p)
			}
			return nil
		}
		c := login(t, h)
		id, st := c.Create("a", smbtest.Opts{Access: readWrite, Disposition: how})
		if st != 0 {
			t.Errorf("%d: %x", how, st)
			continue
		}
		c.Call(wire.CmdWrite, smbtest.WriteBody(id, 0, []byte("two")))
		c.Close(id)
		if got, _ := h.share.get("a"); got != "two" {
			t.Errorf("%d: %q", how, got)
		}
	}
}
