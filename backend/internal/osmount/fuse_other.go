//go:build !linux

package osmount

// WhyNoFUSE: see fuse_linux.go.
func WhyNoFUSE(string) string { return "" }
