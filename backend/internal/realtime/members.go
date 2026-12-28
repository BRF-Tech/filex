package realtime

import (
	"encoding/json"
	"sort"
)

// ── Memberships that end with the right they were given by ──────────────
//
// A room (Subscribe) and a recursive watch (Watch) are each decided by the ws
// handler before they reach the hub, and a socket stays open for days. The
// handler asks again (handlers/ws_members.go) and says here what it found.
//
// A refused membership is SILENCED, not forgotten: nothing is delivered to it
// and it is in nobody's presence strip, but it is asked about again, and is
// heard again once the answer is yes. A permission that is edited is often a
// row taken out and another put in; a membership forgotten between the two
// would leave an open explorer stale until the person walked away and back.
//
// What the client is sent:
//
//	silenced: {"type":"error","path":…,"error":"forbidden"} for the room, the
//	          frame a refused subscribe gets; `watching` with the watches as
//	          they are now, the refused ones under `errors`
//	back:     a `change` ("modify", no name) in the room and an `overflow`
//	          tree_change per watch - it heard nothing in between, so it looks
//	          at everything again - and `watching`

// Membership is one folder an open connection hears about.
type Membership struct {
	Path      string // as the client spelled it
	StorageID int64
	Dir       string
	Refused   string // why it is silenced now, "" while it is heard

	watch *watch // nil: the room
}

// Member is an open connection and what it hears about.
type Member struct {
	Client      *Client
	Memberships []Membership
}

// Verdict is what the handler found for one membership: Reason "" = it may go
// on, anything else silences it.
type Verdict struct {
	Membership
	Reason string
}

// Members lists the connections that hear about some folder. With told, only
// those that were sent `access.changed` since the last such call.
func (h *Hub) Members(told bool) []Member {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Member, 0, len(h.connected))
	for c := range h.connected {
		if told && !c.told {
			continue
		}
		if told {
			c.told = false
		}
		m := Member{Client: c}
		if c.room != "" {
			m.Memberships = append(m.Memberships, Membership{
				Path: c.path, StorageID: c.roomStorage, Dir: c.roomDir, Refused: c.refused,
			})
		}
		for _, w := range c.watches {
			m.Memberships = append(m.Memberships, Membership{
				Path: w.display, StorageID: w.storageID, Dir: w.prefix, Refused: w.refused, watch: w,
			})
		}
		if len(m.Memberships) > 0 {
			out = append(out, m)
		}
	}
	return out
}

// AccessNews is signalled when somebody was sent `access.changed`: their
// memberships are asked about now, not at the next round (Members(true)).
func (h *Hub) AccessNews() <-chan struct{} { return h.news }

// Connected reports how many sockets are open.
func (h *Hub) Connected() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.connected)
}

// Judge applies the verdicts to c's memberships. One that c has left since it
// was listed, or that already is as the verdict says, is passed over.
func (h *Hub) Judge(c *Client, verdicts []Verdict) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, open := h.connected[c]; !open {
		return
	}
	watches := false
	for _, v := range verdicts {
		if v.watch == nil {
			h.judgeRoomLocked(c, v)
		} else if h.judgeWatchLocked(v.watch, v.Reason) {
			watches = true
		}
	}
	if watches {
		h.sendWatchingLocked(c)
	}
}

func (h *Hub) judgeRoomLocked(c *Client, v Verdict) {
	key := RoomKey(v.StorageID, v.Dir)
	if c.room != key || c.path != v.Path || c.refused == v.Reason {
		return
	}
	was := c.refused
	c.refused = v.Reason
	switch {
	case v.Reason == "":
		h.joinLocked(c, key)
		h.broadcastPresenceLocked(key)
		if frame, err := json.Marshal(wireChange{Type: "change", Path: c.path, Action: "modify"}); err == nil {
			trySend(c, frame)
		}
	case was == "":
		h.removeLocked(c, key)
		h.broadcastPresenceLocked(key)
		if frame, err := json.Marshal(map[string]string{"type": "error", "path": c.path, "error": v.Reason}); err == nil {
			trySend(c, frame)
		}
	}
}

// judgeWatchLocked reports whether the watch went from heard to silenced or
// back.
func (h *Hub) judgeWatchLocked(w *watch, reason string) bool {
	if w.refused == reason || !h.watchAliveLocked(w) {
		return false
	}
	was := w.refused
	w.refused = reason
	switch {
	case reason == "":
		w.pending = &watchPending{overflow: true, count: 1, last: ChangeEvent{Action: "modify"}}
		h.armWatchFlushLocked(w, h.now())
	case was == "":
		if w.timer != nil {
			w.timer.Stop()
			w.timer = nil
		}
		w.pending = nil
	default:
		return false
	}
	return true
}

// sendWatchingLocked tells c which of its watches are heard now, in the form
// of the acknowledgement a `watch` gets.
func (h *Hub) sendWatchingLocked(c *Client) {
	roots, refused := []string{}, []map[string]string{}
	for _, w := range c.watches {
		if w.refused == "" {
			roots = append(roots, w.display)
		} else {
			refused = append(refused, map[string]string{"path": w.display, "error": w.refused})
		}
	}
	sort.Strings(roots)
	if frame, err := json.Marshal(map[string]any{"type": "watching", "roots": roots, "errors": refused}); err == nil {
		trySend(c, frame)
	}
}
