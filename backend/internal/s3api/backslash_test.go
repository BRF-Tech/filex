package s3api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/s3api"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

// The storage's server reads a backslash as a separator: S3 leaves no folder
// through one, and no rule about a folder is passed by.
func TestBackslash_S3LeavesNoFolder(t *testing.T) {
	var n *winserver.Neighbours
	hz := newHarnessCfg(t, false, func(c *s3api.Config) {
		c.Resolver = func(int64) (storage.Driver, error) { return n.Driver, nil }
	})
	n = winserver.NewNeighbours(t, hz.store)
	u := hz.user(t, "eve@example.com", model.RoleUser)
	n.Holds(t, hz.store, u, func() winserver.Door {
		const near = "https://s3.filex.test/near/"
		key := hz.key(t, u, protocolauth.IssueRequest{Label: "k"})
		is := func(code int, body string) (string, error) {
			if code >= 300 {
				return "", fmt.Errorf("%d %s", code, body)
			}
			return body, nil
		}
		return winserver.Door{
			Read: func(rel string) (string, error) {
				rec := hz.do(t, key, http.MethodGet, near+hnKeyPath(rel))
				return is(rec.Code, rec.Body.String())
			},
			Write: func(rel, body string) error {
				rec := hz.put(t, key, near+hnKeyPath(rel), []byte(body))
				_, err := is(rec.Code, rec.Body.String())
				return err
			},
			Remove: func(rel string) error {
				rec := hz.do(t, key, http.MethodDelete, near+hnKeyPath(rel))
				_, err := is(rec.Code, rec.Body.String())
				return err
			},
		}
	})
}
