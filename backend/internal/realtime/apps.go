package realtime

import "encoding/json"

// ── Instance-wide notices: an app's approved version changed ────────────
//
// Rooms and watches carry what happens in folders. An app's version is not in
// any folder: when an administrator approves a newer version (or goes back to
// the one before), every open explorer hears `app.updated` so an interface
// that is open on the old version can offer to reload (AppFrame). The frame
// names the app and its version only — apps are installed for the whole
// instance and every signed-in person's action list already names them.

// wireAppUpdated is the frame an open explorer receives.
type wireAppUpdated struct {
	Type    string `json:"type"` // always "app.updated"
	App     string `json:"app"`
	Version string `json:"version"`
}

// Connect registers c for instance-wide notices for as long as its socket
// is open. Unsubscribe (on disconnect) forgets it.
func (h *Hub) Connect(c *Client) {
	h.mu.Lock()
	if h.connected == nil {
		h.connected = make(map[*Client]struct{})
	}
	h.connected[c] = struct{}{}
	h.mu.Unlock()
}

// AppUpdated tells every connected client that app now runs at version.
// Non-blocking per client, like every other frame: a stalled reader misses
// it and loads the new version the next time it opens the app.
func (h *Hub) AppUpdated(app, version string) {
	frame, err := json.Marshal(wireAppUpdated{Type: "app.updated", App: app, Version: version})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.connected {
		select {
		case c.Send <- frame:
		default:
		}
	}
}

// ── "The apps here changed" ─────────────────────────────────────────────
//
// `app.updated` is for an interface that is open: this app, that version.
// `apps.changed` is for everything that LISTS apps - the right-click menu, the
// New menu, the side menu, the details panel, which app opens a kind of file,
// the panel's own list: an app was installed, upgraded, switched on or off or
// removed, an administrator changed its actions or which app opens what, a
// license stopped holding. An open page read that list once and kept it.
//
// It carries NOTHING else (news.go): no app, no version, no list. What an
// account is offered depends on its role, its permissions and its tenant, so
// each client asks for its own list with its own credential.

// AppsChanged tells every open socket. Apps are installed for the whole
// instance: a change of one is every tenant's.
func (h *Hub) AppsChanged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.apps.everywhere = true
	h.apps.arm(h.appsDelay, h.flushApps)
}

// AppsChangedInTenant tells every account of one tenant (a provider id > 0):
// an app switched on or off for that tenant alone. ⚠ Never another tenant's
// sockets, nor the platform's own: the timing alone would tell them.
func (h *Hub) AppsChangedInTenant(providerID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.apps.addTenant(providerID)
	h.apps.arm(h.appsDelay, h.flushApps)
}

func (h *Hub) flushApps() {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.apps.take()
	frame, _ := newsFrames("apps.changed")
	for c := range h.connected {
		if all, _ := p.reaches(c); all {
			trySend(c, frame)
		}
	}
}
