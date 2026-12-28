package handlers

import "time"

// SetWSMembersRecheckEvery shortens how often the folders open sockets listen
// to are asked about again (ws_members.go) and returns the restore. Call it
// before the first socket opens.
func SetWSMembersRecheckEvery(d time.Duration) (restore func()) {
	old := wsMembersRecheckEvery.Load()
	wsMembersRecheckEvery.Store(int64(d))
	return func() { wsMembersRecheckEvery.Store(old) }
}

// RecheckMembers is one round over everybody.
func (h *WS) RecheckMembers() { h.recheckMembers(false) }
