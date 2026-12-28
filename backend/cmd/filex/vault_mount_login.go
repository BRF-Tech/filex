package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/brf-tech/filex/backend/internal/davlogin"
)

// The address of the vault's WebDAV server is random, but no secret from the
// other accounts of the computer: macOS shows it to everybody in the list of
// mounts and in the arguments of the program that mounts, Linux in the same two
// places. So the server also asks for a user name and a password made for this
// mount, which the program that mounts is given where nobody else can read them
// (internal/davlogin), never in an argument.
//
// ⚠ Not on Windows: its WebDAV client sends a password over plain http only
// after an administrator changed a setting (BasicAuthLevel), so asking for one
// would stop the drive from mounting. There the address is not
// in a place an ordinary account can read of another one's: the arguments of its
// programs and the drives of its session are its own.

func newVaultLogin(goos string) (*davlogin.Login, error) {
	if goos == "windows" {
		return nil, nil
	}
	return davlogin.New()
}

// sayLogin tells where the login is, when the person connects a WebDAV client
// themselves. ⚠ The file's name, never the login: this output may be a log.
func (m *vaultMount) sayLogin(w io.Writer) error {
	if m.login == nil {
		return nil
	}
	p, err := m.login.File(m.spool)
	if err != nil {
		return fmt.Errorf("the login file: %w", err)
	}
	fmt.Fprintf(w, "The client asks for a user name and a password: they are the two lines of\n  %s\n(only your account can read it, and it is deleted when this command ends).\n", p)
	return nil
}

// mountWebdavArgs are macOS's mount_webdav arguments: -i asks for the login on
// the terminal, -S keeps it from showing dialogs of its own.
func mountWebdavArgs(label, url, dir string) []string {
	return []string{"-i", "-S", "-v", vaultVolumeName(label), url, dir}
}

// vaultVolumeName is a vault's name as a volume or folder name.
func vaultVolumeName(label string) string {
	s := strings.Map(func(r rune) rune {
		if r == '/' || r == ':' || r < 0x20 {
			return '_'
		}
		return r
	}, label)
	if s == "" || s == "." || s == ".." {
		return "vault"
	}
	return s
}
