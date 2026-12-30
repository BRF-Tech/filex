//go:build !windows && !linux && !darwin

package mountctl

// peer is not asked here: the folder the socket is in lets nobody else in.
func peer(int) (uid int, known bool, err error) { return -1, false, nil }
