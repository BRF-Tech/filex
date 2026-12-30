package smbserve

import (
	"encoding/binary"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// Leases let a client keep what it read of a file (read caching) until the
// server takes that back.
//
// ⚠ Read caching is all that is ever granted, whatever a client asks for. Write
// caching would leave what was saved in the client's memory while the program
// has been told that it is saved; handle caching keeps a file open after the
// program has closed it, and closing is what uploads it here. Giving up read
// caching also needs no answer from the client, so nothing ever waits for one.
//
// It is taken back from everybody else when a file is written, emptied, renamed
// over or deleted here, when the file under the name is another version than the
// one the lease was given for, and when Served.Changed says that it changed.

const (
	leaseRead             uint32 = 0x01
	leaseFlagParentKeySet uint32 = 0x04

	oplockLevelLease uint8 = 0xFF
)

type leaseID struct{ client, key [16]byte }

type leaseRequest struct {
	key       [16]byte
	state     uint32
	parent    [16]byte
	epoch     uint16
	v2        bool
	hasParent bool
}

// parseLeaseRequest reads SMB2_CREATE_REQUEST_LEASE, or its V2 form.
func parseLeaseRequest(data []byte) (*leaseRequest, bool) {
	if len(data) != 32 && len(data) != 52 {
		return nil, false
	}
	q := &leaseRequest{}
	copy(q.key[:], data[:16])
	q.state = binary.LittleEndian.Uint32(data[16:])
	if len(data) == 52 {
		q.v2 = true
		copy(q.parent[:], data[32:48])
		q.epoch = binary.LittleEndian.Uint16(data[48:])
		q.hasParent = binary.LittleEndian.Uint32(data[20:])&leaseFlagParentKeySet != 0
	}
	return q, true
}

type lease struct {
	id    leaseID
	file  string // State table key
	conn  *conn
	v2    bool
	state uint32
	epoch uint16
	opens map[*open]struct{}

	// The version it was given for. written: its own client has changed the file
	// since, so that is not known any more.
	size    int64
	mod     time.Time
	written bool
}

// leases holds every lease of a share. mu is a leaf: breaks are sent after it
// is let go.
type leases struct {
	mu     sync.Mutex
	byID   map[leaseID]*lease
	byFile map[string]map[*lease]struct{}
}

func (ls *leases) init() {
	ls.byID = map[leaseID]*lease{}
	ls.byFile = map[string]map[*lease]struct{}{}
}

// breakNotice is a break to send once the table is unlocked.
type breakNotice struct {
	l       *lease
	current uint32
	epoch   uint16
}

func (ls *leases) takeBackLocked(l *lease) []breakNotice {
	if l.state == 0 {
		return nil
	}
	n := breakNotice{l: l, current: l.state}
	l.state = 0
	if l.v2 {
		l.epoch++
		n.epoch = l.epoch
	}
	return []breakNotice{n}
}

func send(notices []breakNotice) {
	for _, n := range notices {
		n.l.conn.sendLeaseBreak(n)
	}
}

// grant gives an open file the read caching its client asked for. A client that
// has it for the file already, from another open, keeps it unless the file is
// another version by now; then it loses it, and gets it again only once it has
// closed them all.
func (ls *leases) grant(o *open, q *leaseRequest, info FileInfo) {
	o.conn.mu.Lock()
	id := leaseID{o.conn.clientGUID, q.key}
	o.conn.mu.Unlock()
	key := o.handle.Key()

	ls.mu.Lock()
	l := ls.byID[id]
	if l != nil && (l.file != key || l.conn != o.conn) {
		// One key names one file. Declined, which is always allowed.
		ls.mu.Unlock()
		return
	}
	var notices []breakNotice
	if l == nil {
		l = &lease{
			id: id, file: key, conn: o.conn, v2: q.v2, state: q.state & leaseRead, epoch: q.epoch + 1,
			opens: map[*open]struct{}{}, size: info.Size, mod: info.ModTime,
		}
		ls.byID[id] = l
		if ls.byFile[key] == nil {
			ls.byFile[key] = map[*lease]struct{}{}
		}
		ls.byFile[key][l] = struct{}{}
	} else if l.written || l.size != info.Size || !l.mod.Equal(info.ModTime) {
		notices = ls.takeBackLocked(l)
	}
	l.opens[o] = struct{}{}
	o.lease = l
	ls.mu.Unlock()
	send(notices)
}

// release takes an open off its lease. A lease without opens is gone.
func (ls *leases) release(o *open) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	l := o.lease
	if l == nil {
		return
	}
	o.lease = nil
	delete(l.opens, o)
	if len(l.opens) > 0 {
		return
	}
	delete(ls.byID, l.id)
	ls.unfileLocked(l)
}

func (ls *leases) unfileLocked(l *lease) {
	set := ls.byFile[l.file]
	delete(set, l)
	if len(set) == 0 {
		delete(ls.byFile, l.file)
	}
}

// changed takes read caching of a file back from everybody but by, who changed
// it and knows what is in it.
func (ls *leases) changed(file string, by *open) {
	ls.mu.Lock()
	var notices []breakNotice
	for l := range ls.byFile[file] {
		if by != nil && by.lease == l {
			l.written = true
			continue
		}
		notices = append(notices, ls.takeBackLocked(l)...)
	}
	ls.mu.Unlock()
	send(notices)
}

// breakBelow takes back what is cached of p and of everything in it.
func (ls *leases) breakBelow(p string) {
	key := fileKey(p)
	ls.mu.Lock()
	var notices []breakNotice
	for file, set := range ls.byFile {
		if key == "" || file == key || strings.HasPrefix(file, key+"/") {
			for l := range set {
				notices = append(notices, ls.takeBackLocked(l)...)
			}
		}
	}
	ls.mu.Unlock()
	send(notices)
}

// renamed moves the leases of a file to its new name.
func (ls *leases) renamed(oldFile, newFile string) {
	if oldFile == newFile {
		return
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	set := ls.byFile[oldFile]
	if len(set) == 0 {
		return
	}
	delete(ls.byFile, oldFile)
	if ls.byFile[newFile] == nil {
		ls.byFile[newFile] = map[*lease]struct{}{}
	}
	for l := range set {
		l.file = newFile
		ls.byFile[newFile][l] = struct{}{}
	}
}

// sendLeaseBreak writes an SMB2 Lease Break Notification. It has no session in
// its header, so it is not signed.
func (c *conn) sendLeaseBreak(n breakNotice) {
	w := wire.NewWriter(44)
	w.U16(44)
	w.U16(n.epoch)
	w.U32(0) // No acknowledgment: there is nothing to give back but the cache
	w.Bytes(n.l.id.key[:])
	w.U32(n.current)
	w.U32(0)
	w.U32(0) // Reason
	w.U32(0) // Access mask hint
	w.U32(0) // Share mask hint
	_ = c.sendMessage(wire.Header{
		Command:   wire.CmdOplockBreak,
		Flags:     wire.FlagResponse,
		MessageID: ^uint64(0),
	}, w.B, nil)
}

// reply is the RqLs answer of a CREATE, nil when there is no lease.
func (ls *leases) reply(o *open, q *leaseRequest) []byte {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	l := o.lease
	if l == nil || q == nil {
		return nil
	}
	w := wire.NewWriter(52)
	w.Bytes(l.id.key[:])
	w.U32(l.state)
	if q.v2 && q.hasParent {
		w.U32(leaseFlagParentKeySet)
	} else {
		w.U32(0)
	}
	w.U64(0)
	if q.v2 {
		w.Bytes(q.parent[:])
		w.U16(l.epoch)
		w.U16(0)
	}
	return w.B
}
