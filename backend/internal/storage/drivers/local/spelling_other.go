//go:build !windows

package local

func hostHeld() func(dir, name string) (string, error) { return new(diskNames).held }
