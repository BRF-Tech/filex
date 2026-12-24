package dav

// GitHub #201's review: a listing leaves an entry out only when the storage
// itself says that nothing is there. A folder listing that lacks a file and
// says nothing about it is read by a one-way sync client as "that file was
// deleted", and it deletes its own copy. So whatever goes wrong in the middle
// of a listing, the answer is the whole folder or a failure, never a shorter
// list with a 207.

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// lookupStore answers the lookups of a storage's name itself from the n-th
// on, for `times` of them.
type lookupStore struct {
	db.Store
	armed    bool
	n, times int
	asked    int
	answer   func(*model.Storage, error) (*model.Storage, error)
}

func (s *lookupStore) GetStorageByName(ctx context.Context, name string) (*model.Storage, error) {
	st, err := s.Store.GetStorageByName(ctx, name)
	if !s.armed {
		return st, err
	}
	s.asked++
	if s.asked >= s.n && s.asked < s.n+s.times {
		return s.answer(st, err)
	}
	return st, err
}

// listDriver answers List for one folder itself.
type listDriver struct {
	storage.Driver
	rel string
	err error
}

func (l *listDriver) List(ctx context.Context, rel string) ([]storage.Object, error) {
	if rel == l.rel {
		return nil, l.err
	}
	return l.Driver.List(ctx, rel)
}

func seedListing(t *testing.T, ha *harness) {
	t.Helper()
	ha.addStorage(t, "depo", false, false)
	for _, d := range []string{"k", "k/sub"} {
		resp := ha.req(t, "MKCOL", "/dav/depo/"+d, ha.adminEmail, ha.adminPass, "", nil)
		require.Equal(t, http.StatusCreated, resp.StatusCode)
	}
	for _, f := range []string{"k/a.txt", "k/m.txt", "k/z.txt", "k/sub/s.txt"} {
		ha.officePut(t, f, "x")
	}
}

func listAs(ha *harness, target, depth string) *statusCounter {
	r := httptest.NewRequest("PROPFIND", target, nil)
	r.SetBasicAuth(ha.adminEmail, ha.adminPass)
	r.Header.Set("Depth", depth)
	w := &statusCounter{ResponseRecorder: httptest.NewRecorder()}
	ha.h.ServeHTTP(w, r)
	return w
}

// failed reports whether the answer says that something went wrong.
func failed(w *statusCounter) bool {
	for _, c := range w.codes {
		if c >= http.StatusBadRequest {
			return true
		}
	}
	return false
}

var wholeListing = []string{
	"/dav/depo/k/", "/dav/depo/k/a.txt", "/dav/depo/k/m.txt", "/dav/depo/k/sub/", "/dav/depo/k/z.txt",
}

// wholeOrFailed runs a listing once for every lookup it makes, with that one
// (and the times-1 after it) answered by answer.
func wholeOrFailed(t *testing.T, times int, answer func(*model.Storage, error) (*model.Storage, error)) {
	t.Helper()
	var s *lookupStore
	ha := newHarnessStore(t, func(in db.Store) db.Store {
		s = &lookupStore{Store: in, times: times, answer: answer}
		return s
	})
	seedListing(t, ha)
	s.armed = true
	broke := 0
	for n := 1; ; n++ {
		require.Less(t, n, 200, "the listing never got through")
		s.n, s.asked = n, 0
		w := listAs(ha, "/dav/depo/k", "1")
		if s.asked < n {
			require.Equal(t, []int{http.StatusMultiStatus}, w.codes)
			require.Equal(t, wholeListing, hrefsOf(t, w.Body.String()))
			break
		}
		if failed(w) {
			broke++
			continue
		}
		assert.Equal(t, wholeListing, hrefsOf(t, w.Body.String()), "lookup %d was answered wrong: the listing is short and does not say so", n)
	}
	require.Greater(t, broke, 3, "the lookups in the middle of the listing were not reached")
}

func TestPropfind_ADatabaseErrorInTheMiddleIsNotADeletedFile(t *testing.T) {
	down := func(*model.Storage, error) (*model.Storage, error) { return nil, errors.New("database is locked") }
	for name, times := range map[string]int{"one lookup": 1, "from there on": 1000} {
		t.Run(name, func(t *testing.T) { wholeOrFailed(t, times, down) })
	}
}

func TestPropfind_AStorageSwitchedOffInTheMiddleIsNotADeletedFile(t *testing.T) {
	wholeOrFailed(t, 1000, func(st *model.Storage, err error) (*model.Storage, error) {
		if st == nil {
			return st, err
		}
		off := *st
		off.Enabled = false
		return &off, err
	})
}

// An FTP server answers 550 for a folder it does not let the account list,
// and the driver reads 550 as "not found". The folder is there.
func TestPropfind_AFolderThatIsThereAndCannotBeListedIsNotLeftOut(t *testing.T) {
	for _, depth := range []string{"1", "infinity"} {
		ha := newHarness(t)
		seedListing(t, ha)
		inner := ha.h.cfg.Resolver
		ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
			d, err := inner(id)
			return &listDriver{Driver: d, rel: "k/sub", err: storage.ErrNotFound}, err
		}
		w := listAs(ha, "/dav/depo/k", depth)
		assert.True(t, failed(w), "depth %s: the folder is missing from the listing and nothing says so: %s", depth, w.Body.String())
	}
}

// The address asked for: a database that does not answer is no "404 Not
// Found", which says that the whole folder is gone. A storage that does not
// exist still is one, and so is one this address does not reach.
func TestPropfind_ADatabaseErrorIsNotA404(t *testing.T) {
	var s *lookupStore
	ha := newHarnessStore(t, func(in db.Store) db.Store {
		s = &lookupStore{Store: in, n: 1, times: 1000, answer: func(*model.Storage, error) (*model.Storage, error) {
			return nil, errors.New("database is locked")
		}}
		return s
	})
	seedListing(t, ha)
	assert.Equal(t, []int{http.StatusNotFound}, listAs(ha, "/dav/baska", "1").codes)
	s.armed = true
	w := listAs(ha, "/dav/depo/k", "1")
	assert.Equal(t, []int{http.StatusServiceUnavailable}, w.codes)
	assert.NotContains(t, w.Body.String(), "database", "the cause reached the client")
}

// A local disk's own failures come as *fs.PathError, which is what the library
// skips an entry for: a file on a disk that fails, or on a network mount that
// went stale, was missing from a listing that said nothing.
func TestPropfind_AFailingDiskIsNotADeletedFile(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EIO, syscall.ESTALE} {
		raw := &fs.PathError{Op: "stat", Path: "/srv/k", Err: errno}
		for after := 0; after <= 1; after++ {
			w := propfindWith(t, &goneDriver{rel: "k/m.txt", after: after, err: raw}, "", "1")
			assert.True(t, failed(w), "%v, a file, after %d: %s", errno, after, w.Body.String())
		}
		for rel, depth := range map[string]string{"k/sub": "infinity", "k": "1"} {
			ha := newHarness(t)
			seedListing(t, ha)
			inner := ha.h.cfg.Resolver
			ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
				d, err := inner(id)
				return &listDriver{Driver: d, rel: rel, err: raw}, err
			}
			w := listAs(ha, "/dav/depo/k", depth)
			assert.True(t, failed(w), "%v, listing %s: %v %s", errno, rel, w.codes, w.Body.String())
			assert.NotContains(t, w.Body.String(), "/srv/", "the server's own path reached the client")
		}
	}
}

// What the server's account may not read is left out, as ever.
func TestPropfind_AFileTheServerMayNotReadIsLeftOut(t *testing.T) {
	w := propfindWith(t, &goneDriver{rel: "k/m.txt", err: &fs.PathError{Op: "stat", Path: "/srv/k/m.txt", Err: syscall.EACCES}}, "", "1")
	assert.Equal(t, []int{http.StatusMultiStatus}, w.codes)
	assert.Equal(t, []string{"/dav/depo/k/", "/dav/depo/k/a.txt", "/dav/depo/k/sub/", "/dav/depo/k/z.txt"}, hrefsOf(t, w.Body.String()))
}

// namingDriver lists k with one entry the disk could not describe, and does
// not answer for it when it is asked about.
type namingDriver struct {
	storage.Driver
	kind storage.ObjectKind
}

func (d *namingDriver) List(ctx context.Context, rel string) ([]storage.Object, error) {
	objs, err := d.Driver.List(ctx, rel)
	if rel == "k" {
		objs = append(objs, storage.Object{Path: "k/mnt", Name: "mnt", Kind: d.kind,
			Metadata: map[string]string{storage.MetaUnanswered: syscall.ENOTCONN.Error()}})
	}
	return objs, err
}

func (d *namingDriver) Stat(ctx context.Context, rel string) (storage.Object, error) {
	if rel == "k/mnt" {
		return storage.Object{}, &fs.PathError{Op: "stat", Path: "/srv/k/mnt", Err: syscall.ENOTCONN}
	}
	return d.Driver.Stat(ctx, rel)
}

// A dead mount in the folder: a size and a date nobody gave are not sent, and
// neither is a listing without it.
func TestPropfind_AnEntryTheStorageCannotDescribe(t *testing.T) {
	for _, kind := range []storage.ObjectKind{storage.KindDirectory, storage.KindFile, storage.KindSymlink} {
		for _, depth := range []string{"1", "infinity"} {
			ha := newHarness(t)
			seedListing(t, ha)
			inner := ha.h.cfg.Resolver
			ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
				d, err := inner(id)
				return &namingDriver{Driver: d, kind: kind}, err
			}
			w := listAs(ha, "/dav/depo/k", depth)
			assert.True(t, failed(w), "%s, depth %s: %v %s", kind, depth, w.codes, w.Body.String())
			assert.NotContains(t, w.Body.String(), "/srv/")
		}
	}
}
