package handlers

// SetImportMaxEntries lowers how many entries one import goes through, and
// returns the restore.
func SetImportMaxEntries(n int64) (restore func()) {
	old := importMaxEntries.Load()
	importMaxEntries.Store(n)
	return func() { importMaxEntries.Store(old) }
}
