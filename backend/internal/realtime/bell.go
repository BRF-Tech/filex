package realtime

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

// BellChanged tells every socket of the named accounts that their bell has
// something new. Naming nobody (or only ids <= 0) tells nobody. Never blocks.
func (h *Hub) BellChanged(userIDs ...int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bell.addUsers(userIDs)
	h.bell.arm(h.bellDelay, h.flushBell)
}

// BellChangedEverywhere tells every open socket: a notification addressed to
// nobody in particular. ⚠ Not for an install with tenants: the frame's timing
// alone would tell one tenant that something happened in another.
func (h *Hub) BellChangedEverywhere() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bell.everywhere = true
	h.bell.arm(h.bellDelay, h.flushBell)
}

// flushBell sends the gathered frame to each socket once. An account that was
// named hears the plain frame also when everybody was told: its own news is
// not spread over a moment.
func (h *Hub) flushBell() {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.bell.take()
	allFrame, oneFrame := newsFrames("bell.changed")
	for c := range h.connected {
		if all, named := p.reaches(c); named {
			trySend(c, oneFrame)
		} else if all {
			trySend(c, allFrame)
		}
	}
}
