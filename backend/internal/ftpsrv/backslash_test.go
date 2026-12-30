package ftpsrv_test

import (
	"io"
	"strings"
	"testing"

	"github.com/brf-tech/filex/backend/internal/ftpsrv"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

// The storage's server reads a backslash as a separator: FTPS leaves no folder
// through one, and no rule about a folder is passed by.
func TestBackslash_FTPLeavesNoFolder(t *testing.T) {
	var n *winserver.Neighbours
	hz := newHarnessCfg(t, func(c *ftpsrv.Config) {
		c.Resolver = func(int64) (storage.Driver, error) { return n.Driver, nil }
	})
	n = winserver.NewNeighbours(t, hz.store)
	n.Holds(t, hz.store, hz.user(t, "eve@example.com"), func() winserver.Door {
		c := hz.mustLogin(t, "eve@example.com", testPassword)
		t.Cleanup(func() { _ = c.Quit() })
		return winserver.Door{
			Read: func(rel string) (string, error) {
				r, err := c.Retr("/near/" + rel)
				if err != nil {
					return "", err
				}
				b, err := io.ReadAll(r)
				if cerr := r.Close(); err == nil {
					err = cerr
				}
				return string(b), err
			},
			Write:  func(rel, body string) error { return c.Stor("/near/"+rel, strings.NewReader(body)) },
			Remove: func(rel string) error { return c.Delete("/near/" + rel) },
			Move:   func(a, b string) error { return c.Rename("/near/"+a, "/near/"+b) },
		}
	})
}
