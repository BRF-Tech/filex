package dav

// The answers of /dav to a sign-in nobody could judge, and to the listing of a
// folder the server's own account may not read. Both used to say something
// else: a wrong password, and an empty folder.

import (
	"context"
	"io/fs"
	"net/http"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestDav_ASignInTheDatabaseDoesNotAnswerIs503(t *testing.T) {
	var bs *dbtest.BrokenStore
	ha := newHarnessStore(t, func(in db.Store) db.Store { bs = &dbtest.BrokenStore{Store: in}; return bs })
	ha.addStorage(t, "depo", false, false)
	for _, m := range []string{"PROPFIND", http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodOptions} {
		bs.BreakAll("GetUserByEmail", "GetAPITokenByHash")
		resp := ha.req(t, m, "/dav/depo/", ha.adminEmail, ha.adminPass, "", nil)
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, m)
		assert.Empty(t, resp.Header.Get("WWW-Authenticate"), "%s: the client is asked for another password", m)
		assert.NotContains(t, bodyString(t, resp), "locked", "the cause reached the client")
		bs.Break(nil)
		resp = ha.req(t, m, "/dav/depo/", ha.adminEmail, "wrong", "", nil)
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, m)
	}
}

func TestPropfind_AFolderTheServerMayNotReadIsRefused(t *testing.T) {
	raw := &fs.PathError{Op: "open", Path: "/srv/k", Err: syscall.EACCES}
	for rel, want := range map[string]map[string]int{
		"k":     {"0": http.StatusMultiStatus, "1": http.StatusForbidden, "infinity": http.StatusForbidden, "": http.StatusForbidden},
		"":      {"0": http.StatusMultiStatus, "1": http.StatusForbidden},
		"other": {"1": http.StatusMultiStatus, "infinity": http.StatusMultiStatus},
	} {
		for depth, code := range want {
			ha := newHarness(t)
			seedListing(t, ha)
			inner := ha.h.cfg.Resolver
			ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
				d, err := inner(id)
				return &listDriver{Driver: d, rel: rel, err: raw}, err
			}
			asked := "/dav/depo/" + rel
			if rel == "other" {
				asked = "/dav/depo/k"
			}
			w := listAs(ha, asked, depth)
			assert.Equal(t, []int{code}, w.codes, "%q, depth %q: %s", rel, depth, w.Body.String())
			assert.NotContains(t, w.Body.String(), "/srv/", "the server's own path reached the client")
		}
	}
}

// Such a folder inside the one asked for is in its listing: left out, a sync
// client takes it for deleted.
func TestPropfind_AFolderTheServerMayNotReadIsInItsParentsListing(t *testing.T) {
	ha := newHarness(t)
	seedListing(t, ha)
	inner := ha.h.cfg.Resolver
	ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
		d, err := inner(id)
		return &listDriver{Driver: d, rel: "k/sub", err: &fs.PathError{Op: "open", Path: "/srv/k/sub", Err: syscall.EACCES}}, err
	}
	for _, depth := range []string{"1", "infinity"} {
		w := listAs(ha, "/dav/depo/k", depth)
		assert.Equal(t, []int{http.StatusMultiStatus}, w.codes, depth)
		assert.Equal(t, wholeListing, hrefsOf(t, w.Body.String()), depth)
		assert.NotContains(t, w.Body.String(), "/srv/")
	}
}

// Looking costs no listing of its own: what it read is what the library lists,
// which reads a folder up to three times by itself.
type countedLists struct {
	storage.Driver
	n map[string]int
}

func (d *countedLists) List(ctx context.Context, rel string) ([]storage.Object, error) {
	d.n[filepath.ToSlash(rel)]++
	return d.Driver.List(ctx, rel)
}

func TestPropfind_LookingAheadReadsNothingTwice(t *testing.T) {
	ha := newHarness(t)
	seedListing(t, ha)
	d, inner := &countedLists{n: map[string]int{}}, ha.h.cfg.Resolver
	ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
		in, err := inner(id)
		d.Driver = in
		return d, err
	}
	w := listAs(ha, "/dav/depo/k", "1")
	assert.Equal(t, []int{http.StatusMultiStatus}, w.codes)
	assert.LessOrEqual(t, d.n["k"], 3)
}
