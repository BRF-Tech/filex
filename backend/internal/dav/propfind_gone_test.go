package dav

// GitHub #201 (its second observation), task #564: a file deleted while its
// folder is being listed. Office deletes its lock file (`~$x.docx`) as the
// client asks for the folder again; the listing had the name, the question
// about the file found nothing, and x/net/webdav gave the listing up half
// written: a 207 with the files before that one and "Internal Server Error"
// after the XML, a 500 and "superfluous response.WriteHeader" in the log.

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// goneDriver lists what the storage has and then answers err for one of the
// names: from the first question about it, or from the second one on.
type goneDriver struct {
	storage.Driver
	rel   string
	after int
	err   error
	asked int
}

func (g *goneDriver) Stat(ctx context.Context, rel string) (storage.Object, error) {
	if rel == g.rel {
		if g.asked++; g.asked > g.after {
			return storage.Object{}, g.err
		}
	}
	return g.Driver.Stat(ctx, rel)
}

// statusCounter counts the statuses a handler writes.
type statusCounter struct {
	*httptest.ResponseRecorder
	codes []int
}

func (s *statusCounter) WriteHeader(code int) {
	s.codes = append(s.codes, code)
	s.ResponseRecorder.WriteHeader(code)
}

// propfindWith lists /dav/depo/k (a.txt, m.txt, z.txt and the folder sub)
// with gone's driver in place.
func propfindWith(t *testing.T, gone *goneDriver, body, depth string) *statusCounter {
	t.Helper()
	ha := newHarness(t)
	ha.addStorage(t, "depo", false, false)
	for _, d := range []string{"k", "k/sub"} {
		resp := ha.req(t, "MKCOL", "/dav/depo/"+d, ha.adminEmail, ha.adminPass, "", nil)
		require.Equal(t, http.StatusCreated, resp.StatusCode)
	}
	for _, f := range []string{"k/a.txt", "k/m.txt", "k/z.txt", "k/sub/s.txt"} {
		ha.officePut(t, f, "x")
	}
	inner := ha.h.cfg.Resolver
	ha.h.cfg.Resolver = func(id int64) (storage.Driver, error) {
		d, err := inner(id)
		gone.Driver = d
		return gone, err
	}
	r := httptest.NewRequest("PROPFIND", "/dav/depo/k", strings.NewReader(body))
	r.SetBasicAuth(ha.adminEmail, ha.adminPass)
	if depth != "" {
		r.Header.Set("Depth", depth)
	}
	w := &statusCounter{ResponseRecorder: httptest.NewRecorder()}
	ha.h.ServeHTTP(w, r)
	return w
}

// hrefsOf reads a multistatus; it fails on anything that is not one whole
// XML document.
func hrefsOf(t *testing.T, body string) []string {
	t.Helper()
	var ms struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Href string `xml:"href"`
		} `xml:"response"`
	}
	require.NoError(t, xml.Unmarshal([]byte(body), &ms), body)
	require.True(t, strings.HasSuffix(strings.TrimSpace(body), "multistatus>"), "something follows the XML: %s", body)
	out := []string{}
	for _, r := range ms.Responses {
		out = append(out, r.Href)
	}
	return out
}

func TestPropfind_AFileGoneMeanwhileIsLeftOut(t *testing.T) {
	const named = `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><D:getcontentlength/><D:resourcetype/></D:prop></D:propfind>`
	const names = `<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:propname/></D:propfind>`
	for name, body := range map[string]string{"allprop": "", "named": named, "propname": names} {
		for after := 0; after <= 1; after++ {
			w := propfindWith(t, &goneDriver{rel: "k/m.txt", after: after, err: storage.ErrNotFound}, body, "1")
			assert.Equal(t, []int{http.StatusMultiStatus}, w.codes, "%s, gone after %d", name, after)
			assert.Equal(t, []string{"/dav/depo/k/", "/dav/depo/k/a.txt", "/dav/depo/k/sub/", "/dav/depo/k/z.txt"},
				hrefsOf(t, w.Body.String()), "%s, gone after %d", name, after)
		}
	}
}

// A folder gone in the middle of a whole-tree listing: at every question the
// walk asks about it.
func TestPropfind_AFolderGoneMeanwhileIsLeftOut(t *testing.T) {
	for after := 0; after <= 3; after++ {
		w := propfindWith(t, &goneDriver{rel: "k/sub", after: after, err: storage.ErrNotFound}, "", "infinity")
		assert.Equal(t, []int{http.StatusMultiStatus}, w.codes, "gone after %d", after)
		assert.Subset(t, hrefsOf(t, w.Body.String()),
			[]string{"/dav/depo/k/", "/dav/depo/k/a.txt", "/dav/depo/k/m.txt", "/dav/depo/k/z.txt"}, "gone after %d", after)
	}
}

// A storage that fails is not a file that is gone: the listing still says so.
func TestPropfind_AFailingStorageIsNotHidden(t *testing.T) {
	w := propfindWith(t, &goneDriver{rel: "k/m.txt", err: errors.New("backend down")}, "", "1")
	assert.Contains(t, w.codes, http.StatusInternalServerError)
}

// Nothing at the address asked for is still a 404.
func TestPropfind_NothingThereIsStillNotFound(t *testing.T) {
	w := propfindWith(t, &goneDriver{rel: "k", err: storage.ErrNotFound}, "", "1")
	assert.Equal(t, []int{http.StatusNotFound}, w.codes)
}
