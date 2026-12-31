package realtime

import (
	"encoding/json"
	"time"
)

// ── "Your bell has something new" ───────────────────────────────────────
//
// The bell asks for its unread count every 15 seconds. This frame tells it to
// ask now:
//
//	{"type":"bell.changed"}                  (a notification to them)
//	{"type":"bell.changed","scope":"all"}    (a notification to everybody)
//
// It carries nothing else - no event, no words, no path, no count: the client
// asks for its own bell with its own credential, and the server answers as it
// answers the poll (mutes, grants and the tenant included). A socket that
// missed it finds out at its next poll.

// bellDelayDefault is how long a burst of notifications is gathered before
// the frame goes out.
const bellDelayDefault = 250 * time.Millisecond

// bellPending is who has something new since the last frame.
type bellPending struct {
	everywhere bool
	users      map[int64]struct{}
	timer      *time.Timer
}

type wireBellChanged struct {
	Type  string `json:"type"` // always "bell.changed"
	Scope string `json:"scope,omitempty"`
}

// BellChanged tells every socket of the named accounts that their bell has
// something new. Naming nobody (or only ids <= 0) tells nobody. Never blocks.
func (h *Hub) BellChanged(userIDs ...int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range userIDs {
		if id <= 0 {
			continue
		}
		if h.bell.users == nil {
			h.bell.users = make(map[int64]struct{}, len(userIDs))
		}
		h.bell.users[id] = struct{}{}
	}
	h.armBellLocked()
}

// BellChangedEverywhere tells every open socket: a notification addressed to
// nobody in particular. ⚠ Not for an install with tenants: the frame's timing
// alone would tell one tenant that something happened in another.
func (h *Hub) BellChangedEverywhere() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bell.everywhere = true
	h.armBellLocked()
}

// armBellLocked starts the gathering timer when something is pending and none
// is running. Caller holds h.mu.
func (h *Hub) armBellLocked() {
	p := &h.bell
	if p.timer != nil || (!p.everywhere && len(p.users) == 0) {
		return
	}
	p.timer = time.AfterFunc(h.bellDelay, h.flushBell)
}

// flushBell sends the gathered frame to each socket once. An account that was
// named hears the plain frame also when everybody was told: its own news is
// not spread over a moment.
func (h *Hub) flushBell() {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.bell
	h.bell = bellPending{}
	all, err := json.Marshal(wireBellChanged{Type: "bell.changed", Scope: "all"})
	if err != nil {
		return
	}
	one, err := json.Marshal(wireBellChanged{Type: "bell.changed"})
	if err != nil {
		return
	}
	for c := range h.connected {
		if _, named := p.users[c.UserID]; named {
			trySend(c, one)
		} else if p.everywhere {
			trySend(c, all)
		}
	}
}
