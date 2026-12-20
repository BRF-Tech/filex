package dav

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// GitHub #191: what a WebDAV client does is in the file activity log, one row
// per operation, with the protocol, the account and the address. A GET of
// the whole file is a download; a ranged GET (a player, a resumed transfer)
// is not a row of its own.
func TestFileActivityOverWebDAV(t *testing.T) {
	recDB, _ := dbtest.NewTestDB(t)
	rec := activity.New(recDB, "sqlite")
	restore := activity.SetDefault(rec)
	t.Cleanup(func() {
		rec.Close()
		restore()
	})
	ctx := context.Background()
	ha := newHarness(t)
	ha.addStorage(t, "depo", false, false)

	rows := func() []activity.Entry {
		rec.Flush()
		got, _, err := rec.List(ctx, activity.Query{Limit: 50})
		require.NoError(t, err)
		// Oldest first.
		for i, j := 0, len(got)-1; i < j; i, j = i+1, j-1 {
			got[i], got[j] = got[j], got[i]
		}
		return got
	}
	// A row written when the server closes the file can land after the
	// client has its answer: wait for it before the next request.
	waitFor := func(n int) {
		t.Helper()
		require.Eventually(t, func() bool { return len(rows()) >= n }, 5*time.Second, 20*time.Millisecond)
	}

	require.Equal(t, http.StatusCreated, ha.req(t, http.MethodPut, "/dav/depo/hello.txt", ha.adminEmail, ha.adminPass, "merhaba dünya", nil).StatusCode)
	waitFor(1)
	require.Equal(t, http.StatusCreated, ha.req(t, http.MethodPut, "/dav/depo/hello.txt", ha.adminEmail, ha.adminPass, "v2", nil).StatusCode)
	waitFor(2)
	resp := ha.req(t, http.MethodGet, "/dav/depo/hello.txt", ha.adminEmail, ha.adminPass, "", nil)
	require.Equal(t, "v2", bodyString(t, resp))
	waitFor(3)
	resp = ha.req(t, http.MethodGet, "/dav/depo/hello.txt", ha.adminEmail, ha.adminPass, "", map[string]string{"Range": "bytes=1-1"})
	require.Equal(t, http.StatusPartialContent, resp.StatusCode)
	_ = bodyString(t, resp)
	require.Equal(t, http.StatusCreated, ha.req(t, "MKCOL", "/dav/depo/dir", ha.adminEmail, ha.adminPass, "", nil).StatusCode)
	waitFor(4)
	require.Equal(t, http.StatusCreated, ha.req(t, "MOVE", "/dav/depo/hello.txt", ha.adminEmail, ha.adminPass, "",
		map[string]string{"Destination": ha.srv.URL + "/dav/depo/dir/hello.txt"}).StatusCode)
	waitFor(5)
	require.Equal(t, http.StatusNoContent, ha.req(t, http.MethodDelete, "/dav/depo/dir/hello.txt", ha.adminEmail, ha.adminPass, "", nil).StatusCode)
	waitFor(6)

	got := rows()
	var said []string
	for _, e := range got {
		said = append(said, e.Action+" "+e.Path+">"+e.DestPath)
		require.Equal(t, activity.ProtocolWebDAV, e.Protocol, "%+v", e)
		require.Equal(t, ha.adminEmail, e.User, "%+v", e)
		require.Equal(t, "127.0.0.1", e.IP, "%+v", e)
		require.Equal(t, activity.ResultOK, e.Result, "%+v", e)
	}
	require.Len(t, got, 6, "one row per operation, none for the ranged GET: %v", said)
	require.Equal(t, "create /hello.txt>", said[0])
	require.Equal(t, "modify /hello.txt>", said[1])
	require.EqualValues(t, len("merhaba dünya"), *got[1].SizeBefore)
	require.EqualValues(t, 2, *got[1].SizeAfter)
	require.Equal(t, "download /hello.txt>", said[2])
	require.Equal(t, "mkdir /dir>", said[3])
	require.Equal(t, "move /hello.txt>/dir/hello.txt", said[4])
	require.Contains(t, []string{"delete /dir/hello.txt>", "trash /dir/hello.txt>"}, said[5])
}
