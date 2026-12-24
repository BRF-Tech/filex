package dav

// A question the database does not answer, at every door of /dav: 503, and
// the same 503 for a storage the caller may not see and for one that is not
// there. "Not found" is said only when it is known.

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

var errNoDB = errors.New("database is locked")

func noDB(*model.Storage, error) (*model.Storage, error) { return nil, errNoDB }

// brokenStore does not answer the questions it is told not to.
type brokenStore struct {
	db.Store
	list, grants bool
}

func (s *brokenStore) ListEnabledStorages(ctx context.Context) ([]*model.Storage, error) {
	if s.list {
		return nil, errNoDB
	}
	return s.Store.ListEnabledStorages(ctx)
}

func (s *brokenStore) ListFileGrantsByStorageUser(ctx context.Context, storageID, userID int64) ([]*model.FileGrant, error) {
	if s.grants {
		return nil, errNoDB
	}
	return s.Store.ListFileGrantsByStorageUser(ctx, storageID, userID)
}

func TestDav_AWriteTheDatabaseDoesNotAnswerIs503(t *testing.T) {
	var s *lookupStore
	ha := newHarnessStore(t, func(in db.Store) db.Store {
		s = &lookupStore{Store: in, n: 1, times: 1000, answer: noDB}
		return s
	})
	seedListing(t, ha)
	ha.addStorage(t, "other", false, false)
	for _, m := range []string{http.MethodPut, http.MethodDelete, "MKCOL", "LOCK", "PROPPATCH", "MOVE", "COPY"} {
		hdr := map[string]string{"Destination": "/dav/depo/k/new.txt"}
		s.armed = false
		resp := ha.req(t, m, "/dav/baska/x.txt", ha.adminEmail, ha.adminPass, "x", hdr)
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, "%s on a storage that is not there", m)
		s.armed, s.asked = true, 0
		resp = ha.req(t, m, "/dav/depo/k/a.txt", ha.adminEmail, ha.adminPass, "x", hdr)
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, m)
		assert.NotContains(t, bodyString(t, resp), "locked", "the cause reached the client")
	}

	// The destination's storage, the second one asked for.
	s.n, s.asked = 2, 0
	resp := ha.req(t, "COPY", "/dav/depo/k/a.txt", ha.adminEmail, ha.adminPass, "", map[string]string{"Destination": "/dav/other/a.txt"})
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "a COPY's destination")
	s.armed = false
	resp = ha.req(t, "COPY", "/dav/depo/k/a.txt", ha.adminEmail, ha.adminPass, "", map[string]string{"Destination": "/dav/baska/a.txt"})
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

func TestDav_TheRootTheDatabaseDoesNotAnswerIs503(t *testing.T) {
	var s *brokenStore
	ha := newHarnessStore(t, func(in db.Store) db.Store { s = &brokenStore{Store: in}; return s })
	ha.addStorage(t, "depo", false, false)
	s.list = true
	w := listAs(ha, "/dav/", "1")
	assert.Equal(t, []int{http.StatusServiceUnavailable}, w.codes)
	assert.NotContains(t, w.Body.String(), "locked")
}

// A storage the caller has no grant on answers as one that is not there, for
// every method, and also while the grants cannot be read.
func TestDav_AHiddenStorageIsNoOtherThanAMissingOne(t *testing.T) {
	var s *brokenStore
	ha := newHarnessStore(t, func(in db.Store) db.Store { s = &brokenStore{Store: in}; return s })
	ha.addStorage(t, "open", false, false)
	ha.addStorage(t, "gizli", false, true)
	ha.addStorage(t, "salt", true, true)
	dbtest.SeedRegularUser(t, ha.store, "plain@test.local", "UserPass!1")
	resp := ha.req(t, http.MethodPut, "/dav/open/a.txt", "plain@test.local", "UserPass!1", "x", nil)
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	for _, broken := range []bool{false, true} {
		s.grants = broken
		for _, m := range []string{"PROPFIND", http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, "MKCOL", "LOCK", "PROPPATCH", "MOVE", "COPY"} {
			ask := func(storage string) (int, string) {
				r := ha.req(t, m, "/dav/"+storage+"/x.txt", "plain@test.local", "UserPass!1", "", map[string]string{
					"Depth": "0", "Destination": "/dav/" + storage + "/y.txt",
				})
				return r.StatusCode, bodyString(t, r)
			}
			wantCode, wantBody := ask("yok")
			if broken {
				assert.Equal(t, http.StatusServiceUnavailable, wantCode, m)
			} else {
				assert.Equal(t, http.StatusNotFound, wantCode, m)
			}
			for _, hidden := range []string{"gizli", "salt"} {
				code, body := ask(hidden)
				assert.Equal(t, wantCode, code, "%s %s, grants broken: %v", m, hidden, broken)
				assert.Equal(t, wantBody, body, "%s %s, grants broken: %v", m, hidden, broken)
			}
		}
		to := func(storage string) (int, string) {
			r := ha.req(t, "COPY", "/dav/open/a.txt", "plain@test.local", "UserPass!1", "", map[string]string{"Destination": "/dav/" + storage + "/y.txt"})
			return r.StatusCode, bodyString(t, r)
		}
		wantCode, wantBody := to("yok")
		for _, hidden := range []string{"gizli", "salt"} {
			code, body := to(hidden)
			assert.Equal(t, wantCode, code, "a COPY to %s, grants broken: %v", hidden, broken)
			assert.Equal(t, wantBody, body, "a COPY to %s, grants broken: %v", hidden, broken)
		}
	}
}
