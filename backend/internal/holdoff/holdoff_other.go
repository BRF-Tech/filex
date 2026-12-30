//go:build !linux && !windows

package holdoff

func open(func()) system { return nil }
