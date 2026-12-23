package handlers

import "time"

// SetResumableRecheck shortens how often an upload in one request is asked
// again whether it may go on, and returns the restore.
func SetResumableRecheck(d time.Duration) (restore func()) {
	old := resumableRecheck.Swap(int64(d))
	return func() { resumableRecheck.Store(old) }
}
