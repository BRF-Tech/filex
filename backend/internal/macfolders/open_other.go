//go:build !(darwin && cgo && mas)

package macfolders

// openBookmark: this engine relies on what the app has open.
func openBookmark([]byte) error { return nil }
