package sftpsrv_test

import (
	"io"
	"testing"

	"github.com/brf-tech/filex/backend/internal/sftpsrv"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

// The storage's server reads a backslash as a separator: SFTP leaves no folder
// through one, and no rule about a folder is passed by.
func TestBackslash_SFTPLeavesNoFolder(t *testing.T) {
	var n *winserver.Neighbours
	hz := newHarnessCfg(t, func(c *sftpsrv.Config) {
		c.Resolver = func(int64) (storage.Driver, error) { return n.Driver, nil }
	})
	n = winserver.NewNeighbours(t, hz.store)
	n.Holds(t, hz.store, hz.user(t, "eve@example.com"), func() winserver.Door {
		cl := hz.mustDial(t, "eve@example.com", testPassword)
		t.Cleanup(func() { _ = cl.Close() })
		return winserver.Door{
			Read: func(rel string) (string, error) {
				f, err := cl.Open("/near/" + rel)
				if err != nil {
					return "", err
				}
				defer f.Close()
				b, err := io.ReadAll(f)
				return string(b), err
			},
			Write:  func(rel, body string) error { return putFile(cl, "/near/"+rel, body) },
			Remove: func(rel string) error { return cl.Remove("/near/" + rel) },
			Move:   func(a, b string) error { return cl.PosixRename("/near/"+a, "/near/"+b) },
		}
	})
}
