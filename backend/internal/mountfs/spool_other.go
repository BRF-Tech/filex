//go:build !linux

package mountfs

import "os"

// spoolName leaves the spool its name: there is no /proc to find an unlinked
// file in, and Windows does not delete an open one anyway.
func spoolName(f *os.File) string { return f.Name() }

func removeSpool(name string) { _ = os.Remove(name) }
