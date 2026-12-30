//go:build !windows

package mountsmb

func claim(string) (release func(), free bool) { return func() {}, true }

func alone() (release func(), yes bool) { return func() {}, true }
