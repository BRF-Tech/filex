package realtime

import (
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// ── Sealed notes between the people of an encrypted folder (#630) ───────
//
// Several computers can have one encrypted folder open. They tell each other
// what they do there - "I am editing this", "I saved it", "it has a new name" -
// in notes sealed with a key the server does not have (internal/e2enote and
// packages/core lib/e2enote do the sealing). This file is the server's half:
// who is in, and passing a note on.
//
//	client → server
//	  {"type":"e2e.join","path":"docs://Muhasebe"}
//	  {"type":"e2e.leave","path":"docs://Muhasebe"}
//	  {"type":"e2e.note","path":"docs://Muhasebe","key":…,"sn":…,"ctr":…,"ct":…}
//	server → client
//	  {"type":"e2e.joined","path":…,"conn":7,"now":…,"members":[…]}
//	  {"type":"e2e.note","path":…,"from":{…},"key":…,"sn":…,"ctr":…,"ct":…}
//	  {"type":"e2e.left","path":…,"error":"forbidden"}
//
// Membership is of the encrypted folder's ROOT and is not a room: a browser
// that walks into a sub-folder changes rooms and stays a member, and a mount,
// which is in no room, can be one. A member is in nobody's presence strip.
//
// The rules the hub keeps:
//
//   - only a member's note is passed on, and only to the other members. The ws
//     handler decides who may be one (handlers/ws_e2enote.go), asks again
//     while they stay, and takes them out here (DropE2E);
//   - the SENDER is stamped here from the connection. Whatever a client writes
//     about who it is never leaves the parser: every member knows the folder
//     key, so the seal cannot say who sealed;
//   - a note is not opened, not kept and not logged. Its size, its shape and
//     how many a connection sends in a second are all that is looked at;
//   - like every frame, one is sent without blocking: a member that is not
//     reading misses it. A note only announces, the truth is the file on the
//     server (docs/REALTIME.md).

const (
	// E2ENoteMaxSealed is the most a sealed note may be, in bytes.
	E2ENoteMaxSealed = 4096
	// E2ENotesPerSecond is how many notes one connection may send in a second,
	// over all its folders; as many may come at once.
	E2ENotesPerSecond = 10
	// E2EMaxFolders is how many encrypted folders one connection may be a
	// member of.
	E2EMaxFolders = 64

	e2eKeyIDLen = 8
	e2eSNLen    = 16
	// e2eMaxCtr is the largest whole number a browser counts to exactly.
	e2eMaxCtr = 1<<53 - 1
)

// Why a note was not passed on, as the error frame names it.
const (
	E2ENotMember   = "not_member"
	E2EMalformed   = "malformed"
	E2ETooLarge    = "too_large"
	E2ERateLimited = "rate_limited"
	E2ETooMany     = "too_many"
)

// E2ENote is a sealed note as a client sends it.
type E2ENote struct {
	Key string `json:"key"` // the folder key's id (8 bytes, base64url)
	SN  string `json:"sn"`  // the sender's random bytes (16 bytes, base64url)
	Ctr uint64 `json:"ctr"` // the sender's counter under sn, from 1
	CT  string `json:"ct"`  // the sealed note (base64url)
}

// E2EMember is one connection in an encrypted folder, as the server knows it.
type E2EMember struct {
	Conn   int64  `json:"conn"`
	User   int64  `json:"user"`
	UID    string `json:"uid"` // Client.Identity: people behind one proxy token apart
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
}

type wireE2EJoined struct {
	Type    string      `json:"type"` // always "e2e.joined"
	Path    string      `json:"path"`
	Conn    int64       `json:"conn"`
	Now     int64       `json:"now"` // the server's clock, Unix milliseconds
	Members []E2EMember `json:"members"`
}

type wireE2ENote struct {
	Type string    `json:"type"` // always "e2e.note"
	Path string    `json:"path"`
	From E2EMember `json:"from"`
	E2ENote
}

type wireE2ELeft struct {
	Type  string `json:"type"` // always "e2e.left"
	Path  string `json:"path"`
	Error string `json:"error"`
}

// E2EMembership is one encrypted folder a connection is a member of.
type E2EMembership struct {
	StorageID int64
	Dir       string // normalizeDir form
	Path      string // the client's own spelling, echoed in frames
}

func (m E2EMembership) key() string { return RoomKey(m.StorageID, m.Dir) }

func (c *Client) e2eMember() E2EMember {
	return E2EMember{Conn: c.ID, User: c.UserID, UID: c.Identity(), Name: c.Name, Avatar: c.Avatar}
}

// JoinE2E makes c a member of the encrypted folder (storageID, dir) and tells
// it so, with the other members. The caller has decided that c may
// (handlers/ws_e2enote.go). Joining again answers again. The answer is "" or
// E2ETooMany.
func (h *Hub) JoinE2E(c *Client, storageID int64, dir, displayPath string) string {
	m := E2EMembership{StorageID: storageID, Dir: normalizeDir(dir), Path: displayPath}
	key := m.key()
	h.mu.Lock()
	defer h.mu.Unlock()
	// One spelling names one folder: if it meant another one before (a storage
	// took another's name), that membership is over.
	for k, old := range c.e2e {
		if old.Path == displayPath && k != key {
			h.leaveE2ELocked(c, k)
		}
	}
	if _, in := c.e2e[key]; !in && len(c.e2e) >= E2EMaxFolders {
		return E2ETooMany
	}
	if c.e2e == nil {
		c.e2e = map[string]E2EMembership{}
	}
	c.e2e[key] = m
	if h.e2e == nil {
		h.e2e = map[string]map[*Client]struct{}{}
	}
	if h.e2e[key] == nil {
		h.e2e[key] = map[*Client]struct{}{}
	}
	h.e2e[key][c] = struct{}{}

	members := []E2EMember{}
	for other := range h.e2e[key] {
		if other != c {
			members = append(members, other.e2eMember())
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Conn < members[j].Conn })
	if frame, err := json.Marshal(wireE2EJoined{
		Type: "e2e.joined", Path: displayPath, Conn: c.ID, Now: h.now().UnixMilli(), Members: members,
	}); err == nil {
		trySend(c, frame)
	}
	return ""
}

// LeaveE2E ends c's membership of the folder it calls displayPath, if it has
// one. Nothing is sent.
func (h *Hub) LeaveE2E(c *Client, displayPath string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if key, ok := c.e2eKeyOf(displayPath); ok {
		h.leaveE2ELocked(c, key)
	}
}

// DropE2E ends one membership from the server's side and tells c why: it may
// no longer read the folder, or the folder is not encrypted any more.
func (h *Hub) DropE2E(c *Client, m E2EMembership, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, in := c.e2e[m.key()]; !in {
		return
	}
	h.leaveE2ELocked(c, m.key())
	if frame, err := json.Marshal(wireE2ELeft{Type: "e2e.left", Path: m.Path, Error: reason}); err == nil {
		trySend(c, frame)
	}
}

// E2EMemberships is what c is a member of now.
func (h *Hub) E2EMemberships(c *Client) []E2EMembership {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]E2EMembership, 0, len(c.e2e))
	for _, m := range c.e2e {
		out = append(out, m)
	}
	return out
}

// NoteE2E passes c's sealed note on to the other members of the folder c calls
// displayPath. The answer is "" or why it was not passed on.
func (h *Hub) NoteE2E(c *Client, displayPath string, n E2ENote) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	// Counted first: a refused note costs the server the same as a good one.
	if !c.takeE2ENoteLocked(h.now()) {
		return E2ERateLimited
	}
	key, ok := c.e2eKeyOf(displayPath)
	if !ok {
		return E2ENotMember
	}
	if why := n.problem(); why != "" {
		return why
	}
	from := c.e2eMember()
	for other := range h.e2e[key] {
		if other == c {
			continue
		}
		frame, err := json.Marshal(wireE2ENote{Type: "e2e.note", Path: other.e2e[key].Path, From: from, E2ENote: n})
		if err != nil {
			continue
		}
		trySend(other, frame)
	}
	return ""
}

// problem is what is wrong with a note's shape. The fields are held to what a
// sealed note is, so the channel carries nothing else in the clear.
func (n E2ENote) problem() string {
	if len(n.CT) > base64.RawURLEncoding.EncodedLen(E2ENoteMaxSealed) {
		return E2ETooLarge
	}
	if !isB64Bytes(n.Key, e2eKeyIDLen) || !isB64Bytes(n.SN, e2eSNLen) || n.Ctr < 1 || n.Ctr > e2eMaxCtr {
		return E2EMalformed
	}
	// The decoder skips line breaks, so they are refused by name.
	ct, err := base64.RawURLEncoding.Strict().DecodeString(n.CT)
	if err != nil || len(ct) == 0 || strings.ContainsAny(n.CT, "\r\n") {
		return E2EMalformed
	}
	return ""
}

// isB64Bytes reports whether s is n bytes in unpadded base64url. The length is
// asked first: the decoder skips line breaks.
func isB64Bytes(s string, n int) bool {
	if len(s) != base64.RawURLEncoding.EncodedLen(n) {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == n
}

func (c *Client) e2eKeyOf(displayPath string) (string, bool) {
	for k, m := range c.e2e {
		if m.Path == displayPath {
			return k, true
		}
	}
	return "", false
}

// takeE2ENoteLocked counts one note against c's allowance. Caller holds Hub.mu.
func (c *Client) takeE2ENoteLocked(now time.Time) bool {
	if c.e2eNoteAt.IsZero() {
		c.e2eNotes = E2ENotesPerSecond
	} else if gone := now.Sub(c.e2eNoteAt).Seconds(); gone > 0 {
		c.e2eNotes = min(E2ENotesPerSecond, c.e2eNotes+gone*E2ENotesPerSecond)
	}
	c.e2eNoteAt = now
	if c.e2eNotes < 1 {
		return false
	}
	c.e2eNotes--
	return true
}

// leaveE2ELocked ends one membership. Caller holds h.mu.
func (h *Hub) leaveE2ELocked(c *Client, key string) {
	delete(c.e2e, key)
	delete(h.e2e[key], c)
	if len(h.e2e[key]) == 0 {
		delete(h.e2e, key)
	}
}

// leaveAllE2ELocked ends every membership of a connection that is gone. Caller
// holds h.mu.
func (h *Hub) leaveAllE2ELocked(c *Client) {
	for key := range c.e2e {
		h.leaveE2ELocked(c, key)
	}
}
