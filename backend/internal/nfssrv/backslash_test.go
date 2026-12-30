package nfssrv_test

import (
	"io"
	"testing"

	"github.com/brf-tech/filex/backend/internal/nfssrv"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

// The storage's server reads a backslash as a separator: NFS leaves no folder
// through one, and no rule about a folder is passed by.
func TestBackslash_NFSLeavesNoFolder(t *testing.T) {
	var n *winserver.Neighbours
	hz := newHarnessCfg(t, func(c *nfssrv.Config) {
		c.Resolver = func(int64) (storage.Driver, error) { return n.Driver, nil }
	})
	n = winserver.NewNeighbours(t, hz.store)
	u := hz.user(t, "eve@example.com")
	n.Holds(t, hz.store, u, func() winserver.Door {
		target := hz.mustMount(t, hz.export(t, u, protocolauth.IssueExportRequest{Storage: "near"}))
		return winserver.Door{
			Read: func(rel string) (string, error) {
				f, err := target.Open("/" + rel)
				if err != nil {
					return "", err
				}
				defer f.Close()
				b, err := io.ReadAll(f)
				return string(b), err
			},
			Write: func(rel, body string) error {
				f, err := target.OpenFile("/"+rel, 0o644)
				if err != nil {
					return err
				}
				_, err = f.Write([]byte(body))
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				return err
			},
			Remove: func(rel string) error { return target.Remove("/" + rel) },
		}
	})
}
