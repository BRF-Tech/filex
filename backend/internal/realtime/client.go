// Package realtime implements the WebSocket hub behind filex's live
// collaboration surface: per-folder "rooms" that broadcast (1) file-change
// events so every viewer's listing updates without a manual refresh and
// (2) presence so viewers can see who else is in the same folder and which
// file each is focused on.
//
// The package is transport-agnostic: it knows nothing about net/http or
// coder/websocket. The HTTP handler (internal/api/handlers/ws.go) owns the
// socket lifecycle and feeds parsed client intents (subscribe/focus) into the
// Hub, while the Hub pushes JSON frames back out through each Client's Send
// channel. That split keeps the Hub unit-testable with fake clients and no
// network — see hub_test.go.
package realtime

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// clientSeq hands out process-unique client ids so two connections from the
// same user (e.g. two browser tabs) are still distinguishable inside a room.
var clientSeq atomic.Int64

// Client is one live WebSocket connection's presence in the hub. It carries
// the identity used for presence plus a buffered Send channel the hub writes
// outbound JSON frames to; the handler's write pump drains it to the socket.
//
// The room/file/path fields are mutated only under Hub.mu, so a Client must
// not be shared across hubs. Send is created buffered — the hub uses a
// non-blocking send so one slow/stalled reader can never wedge a broadcast
// (a dropped frame degrades to a missed live update, which the next event or
// a manual refresh corrects).
type Client struct {
	ID     int64  // process-unique connection id
	UserID int64  // authenticated user id (0 = anonymous, unused today)
	Name   string // display name shown in presence
	Avatar string // profile picture shown in presence ("" = draw initials)
	Send   chan []byte

	// PresenceKey (from the ticket) distinguishes end users behind a shared
	// proxy token; see realtime.Ticket.PresenceKey. Set once before any hub
	// interaction. Empty for native (cookie) sessions.
	PresenceKey string

	// Confinement carried by a ticket-authenticated connection (embedded
	// contexts like work.example.com proxy a root-confined token). When Confined is
	// true the client may only subscribe to rooms within (ConfineAdapter,
	// ConfineRel). Cookie-authenticated connections leave Confined=false and
	// rely on RBAC alone. Set once before any hub interaction.
	Confined       bool
	ConfineAdapter string
	ConfineRel     string

	// Tenant is the provider id of the tenant this connection's account
	// belongs to on a multi-tenant install, 0 for the platform's own accounts
	// and on a single-tenant install. A tenant's `access.changed` news reaches
	// only its own sockets (access.go). Set once before any hub interaction.
	Tenant int64

	// TokenID is the API token the connection was opened with (directly, or
	// through a ticket it minted), 0 for a signed-in session. Set once before
	// any hub interaction. What the connection listens to, and a membership of
	// an encrypted folder, end with the token (handlers/ws_members.go,
	// handlers/ws_e2enote.go).
	TokenID int64

	// access is signalled when this connection is told that its access may have
	// changed (AccessNews).
	access chan struct{}

	// Guarded by Hub.mu.
	room string // current room key ("" = not subscribed)
	path string // display path the client subscribed to ("<adapter>://<dir>")
	file string // currently focused file name ("" = none)
	// roomStorage and roomDir are what room was made of; refused is why the
	// client is out of the room it asked for, "" while it is in it
	// (members.go).
	roomStorage int64
	roomDir     string
	refused     string
	// told: it was sent `access.changed` since Members last asked (members.go).
	told bool
	// watches are this connection's recursive subscriptions (watch.go).
	watches []*watch
	// e2e is the encrypted folders this connection is a member of, by room key,
	// and what is left of its notes' allowance (e2enote.go).
	e2e       map[string]E2EMembership
	e2eNotes  float64
	e2eNoteAt time.Time
}

// AccessNews is signalled whenever the connection is sent `access.changed`
// (access.go), sent or dropped: whoever holds an answer about this
// connection's rights asks it again. Several changes may be one signal.
func (c *Client) AccessNews() <-chan struct{} { return c.access }

// tellAccess is trySend for an `access.changed` frame, and the signal with it.
func (c *Client) tellAccess(frame []byte) {
	trySend(c, frame)
	select {
	case c.access <- struct{}{}:
	default:
	}
}

// Identity is the presence identity this client is de-duplicated and
// self-filtered by: the filex user id, refined by the per-end-user PresenceKey
// when an embedded host supplied one. Two tabs of the same person share an
// identity (one roster entry); two work users behind one proxy token do not.
func (c *Client) Identity() string {
	if c.PresenceKey != "" {
		return strconv.FormatInt(c.UserID, 10) + "/" + c.PresenceKey
	}
	return strconv.FormatInt(c.UserID, 10)
}

// AllowsPath reports whether this client may subscribe to (adapter, rel). An
// unconfined client may go anywhere (RBAC still applies); a confined client is
// restricted to its ticket's root and everything under it.
func (c *Client) AllowsPath(adapter, rel string) bool {
	if !c.Confined {
		return true
	}
	if adapter != c.ConfineAdapter {
		return false
	}
	if c.ConfineRel == "" {
		return true
	}
	return rel == c.ConfineRel || strings.HasPrefix(rel, c.ConfineRel+"/")
}

// NewClient builds a Client with a unique id and a buffered send channel.
// buffer sizes the outbound queue; a small value (e.g. 16) is plenty for
// presence + change frames.
func NewClient(userID int64, name string, buffer int) *Client {
	if buffer <= 0 {
		buffer = 16
	}
	return &Client{
		ID:     clientSeq.Add(1),
		UserID: userID,
		Name:   name,
		Send:   make(chan []byte, buffer),
		access: make(chan struct{}, 1),
	}
}
