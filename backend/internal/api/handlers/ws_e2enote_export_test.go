package handlers

import "time"

// SetE2ERecheckEvery shortens how often a membership of an encrypted folder's
// channel is asked again (ws_e2enote.go) and returns the restore. A test calls
// it before the socket opens.
func SetE2ERecheckEvery(d time.Duration) (restore func()) {
	old := e2eRecheckEvery.Load()
	e2eRecheckEvery.Store(int64(d))
	return func() { e2eRecheckEvery.Store(old) }
}
