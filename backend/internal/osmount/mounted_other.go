//go:build !linux && !darwin

package osmount

// isMount: see mounted_unix.go. A drive is a letter on Windows.
func isMount(string) bool { return false }
