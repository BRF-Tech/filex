package dav

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// The first question about the storage goes unanswered and the next ones do
// not.
func TestDav_AReadTheDatabaseDoesNotAnswerIs503(t *testing.T) {
	var s *lookupStore
	ha := newHarnessStore(t, func(in db.Store) db.Store {
		s = &lookupStore{Store: in, n: 1, times: 1, answer: noDB}
		return s
	})
	seedListing(t, ha)
	dbtest.SeedRegularUser(t, ha.store, permUser, permPass)
	u, err := ha.store.GetUserByEmail(context.Background(), permUser)
	require.NoError(t, err)
	require.NoError(t, ha.store.SetUserPermissionOverrides(context.Background(), u.ID, map[string]string{string(perm.FilesDownload): model.PermDeny}, nil))
	perm.Invalidate()
	t.Cleanup(perm.Invalidate)
	resp := ha.req(t, http.MethodGet, "/dav/depo/k/a.txt", permUser, permPass, "", nil)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	s.armed = true
	resp = ha.req(t, http.MethodGet, "/dav/depo/k/a.txt", permUser, permPass, "", nil)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.NotEqual(t, "x", bodyString(t, resp))
}
