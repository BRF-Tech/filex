//go:build !windows

package mountctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The sockets are in a folder only this user can enter, and both ends ask the
// system who the other is.
//
// ⚠ A socket's path has room for 104 bytes on macOS and 108 on Linux, the NUL
// included. ~/.filex/run is where they are; where that is too long, or is on a
// disk that takes no sockets, it is /tmp/filex-<user id>. Not the TMPDIR of the
// process: the one that asks may have another than the one that mounted.

const (
	sockPrefix = "mount-"
	sockSuffix = ".sock"
)

func pathMax() int {
	if runtime.GOOS == "linux" {
		return 107
	}
	return 103
}

// folders is where the sockets may be, the best first.
func folders() []string {
	var out []string
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		out = append(out, filepath.Join(home, ".filex", "run"))
	}
	return append(out, filepath.Join(shortTemp, "filex-"+strconv.Itoa(os.Getuid())))
}

// shortTemp is a folder every user can write to (tests have their own).
var shortTemp = "/tmp"

// private refuses a folder that is not this user's alone. Somebody else can
// have made the one in /tmp first, or a link in its place.
func private(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(sys.Uid) != os.Getuid() || st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is not a private folder of this user", dir)
	}
	return nil
}

func listen() (net.Listener, string, error) {
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return nil, "", err
	}
	name := sockPrefix + hex.EncodeToString(id) + sockSuffix
	var failed []error
	for _, dir := range folders() {
		addr := filepath.Join(dir, name)
		if len(addr) > pathMax() {
			failed = append(failed, fmt.Errorf("%s is too long a path for a socket", dir))
			continue
		}
		err := os.MkdirAll(dir, 0o700)
		if err == nil {
			err = private(dir)
		}
		if err != nil {
			failed = append(failed, err)
			continue
		}
		ln, err := net.Listen("unix", addr)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		_ = os.Chmod(addr, 0o600)
		return &checked{ln}, addr, nil
	}
	return nil, "", errors.Join(failed...)
}

// checked hangs up on everybody but this user.
type checked struct{ net.Listener }

func (l *checked) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if ours(c) == nil {
			return c, nil
		}
		_ = c.Close()
	}
}

var errOther = errors.New("the other end of this channel is not this user")

// self is this user (tests are somebody else).
var self = os.Getuid

func ours(c net.Conn) error {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return err
	}
	uid, known := -1, false
	var perr error
	if err := raw.Control(func(fd uintptr) { uid, known, perr = peer(int(fd)) }); err != nil {
		return err
	}
	if perr != nil {
		return perr
	}
	if known && uid != self() {
		return errOther
	}
	return nil
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	if err := private(filepath.Dir(addr)); err != nil {
		return nil, err
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", addr)
	if err != nil {
		return nil, err
	}
	if err := ours(c); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// addresses are the sockets there are. One that a killed mount left behind is
// removed.
func addresses() ([]string, error) {
	var out []string
	for _, dir := range folders() {
		if private(dir) != nil {
			continue
		}
		all, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range all {
			addr := filepath.Join(dir, e.Name())
			if !strings.HasPrefix(e.Name(), sockPrefix) || !strings.HasSuffix(e.Name(), sockSuffix) {
				continue
			}
			c, err := net.DialTimeout("unix", addr, dialWithin)
			if err == nil {
				_ = c.Close()
				out = append(out, addr)
				continue
			}
			// ⚠ Not a fresh one: between its bind and its listen a socket
			// refuses too.
			if st, serr := e.Info(); errors.Is(err, syscall.ECONNREFUSED) && serr == nil && time.Since(st.ModTime()) > time.Minute {
				_ = os.Remove(addr)
			}
		}
	}
	return out, nil
}
