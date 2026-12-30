package mountctl

import "golang.org/x/sys/unix"

// peer is the user at the other end of the socket.
func peer(fd int) (uid int, known bool, err error) {
	c, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return -1, false, err
	}
	return int(c.Uid), true, nil
}
