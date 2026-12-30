//go:build !linux && !darwin && !windows

package osnotice

func command(string, string) (args, env []string) { return nil, nil }
