package main

import (
	"fmt"
	"io"
)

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
