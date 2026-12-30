//go:build darwin

package readableplace

import "golang.org/x/sys/unix"

func check(dir, real string, tree bool) []found {
	unknown := []found{{path: dir, at: real, kind: Unknown}}
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return unknown
	}
	// Some room for one attached in between.
	list := make([]unix.Statfs_t, n+8)
	if n, err = unix.Getfsstat(list, unix.MNT_NOWAIT); err != nil {
		return unknown
	}
	var mounts []attached
	for _, m := range list[:n] {
		mounts = append(mounts, attached{
			at:     unix.ByteSliceToString(m.Mntonname[:]),
			fstype: unix.ByteSliceToString(m.Fstypename[:]),
			from:   unix.ByteSliceToString(m.Mntfromname[:]),
		})
	}
	return judge(dir, real, mounts, tree, true)
}
