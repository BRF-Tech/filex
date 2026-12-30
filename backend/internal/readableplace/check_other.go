//go:build !linux && !darwin && !windows

package readableplace

// check: `filex mount` attaches nothing on these systems.
func check(string, string, bool) []found { return nil }
