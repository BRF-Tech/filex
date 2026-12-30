// Package davlogin is the sign-in of a WebDAV server filex runs on this
// computer for the system's own client: a random user name and password for one
// mount, asked for on every request, and the ways to hand them to the program
// that mounts without another account seeing them.
//
// The address of such a server is no secret from the computer's other accounts:
// a system may show it in its list of mounts and in the arguments of the
// program that mounted it. So nothing here ever puts the password in an
// argument, an address, an environment variable or a log.
//
// It knows nothing about what is served: `filex vault mount` uses it, and any
// other drive on 127.0.0.1 can.
package davlogin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Login is one mount's user name and password. A nil *Login asks for nothing.
type Login struct{ user, password string }

// New makes a random one.
func New() (*Login, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return &Login{user: "filex-" + hex.EncodeToString(b[:8]), password: hex.EncodeToString(b[8:])}, nil
}

// Password is a login whose user name the program that asks has already, as
// mount_smbfs has it from the address: only the password is typed for it.
func Password(password string) *Login { return &Login{password: password} }

// Format keeps the password out of whatever prints the value (%v, %+v, %#v).
func (l *Login) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "davlogin(hidden)") }

// Require lets a request through to next only with this login (401 without).
func (l *Login) Require(next http.Handler) http.Handler {
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if same(user, l.user)&same(password, l.password) != 1 {
			Refuse(w, r, "filex", "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func same(a, b string) int {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:])
}

// File writes the user name and the password, a line each, to a file in dir
// that only this account can read, for a WebDAV client the person opens
// themselves. The caller removes it (or dir) when the mount ends.
func (l *Login) File(dir string) (string, error) {
	p := filepath.Join(dir, "login.txt")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.WriteString(f, l.lines())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return p, err
}

func (l *Login) lines() string { return l.user + "\n" + l.password + "\n" }

// Input is what a program that asks for a user name and then a password on its
// standard input is given (gio, mount.davfs). Without a login both are empty.
func (l *Login) Input() io.Reader {
	if l == nil {
		return strings.NewReader("\n\n")
	}
	return strings.NewReader(l.lines())
}

// hide takes the login out of a program's output.
func (l *Login) hide(s string) string {
	for _, secret := range []string{l.password, l.user} {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "(hidden)")
		}
	}
	return s
}
