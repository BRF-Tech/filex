package dav

// A PUT the version snapshot could not be taken for is refused (503), and the
// refusal used to carry the snapshot's error word for word: "could not
// preserve the existing file: open /srv/<storage root>/…: input/output
// error". That names the storage's place on the server's disk. The client is
// told what happened and given a request id; the cause goes to the log under
// the same id (task #425).
//
// Break: put err.Error() back into preGate's snapshot refusal (dav.go) and
// the answer names the storage root.

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/writehook"
)

func TestDav_SnapshotRefusalNamesNoPathOfTheServer(t *testing.T) {
	logs := logged(t)
	ha := newHarness(t)
	st := ha.addStorage(t, "depo", false, false)
	root := ha.storageRoot(t, st)
	srv := hnServer(t, ha)

	writehook.ConfigureOverwriteGuard(func(_ context.Context, _ int64, rel string) error {
		return &fs.PathError{Op: "open", Path: filepath.Join(root, ".filex-versions", rel), Err: syscall.EIO}
	})
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })

	status, msg := hnDo(t, srv, http.MethodPut, hnPath("depo", "rapor.txt"), ha.adminEmail, ha.adminPass, "yeni", nil)
	require.Equal(t, http.StatusServiceUnavailable, status, msg)
	assert.Contains(t, msg, "could not preserve the existing file")
	assert.NotContains(t, msg, root, "the answer names the storage root")
	assert.NotContains(t, msg, filepath.ToSlash(root), "the answer names the storage root")
	assert.NotContains(t, msg, "input/output error", "the guard's own words reached the client")

	m := regexp.MustCompile(`request id ([0-9a-f]{16})`).FindStringSubmatch(msg)
	require.Len(t, m, 2, "the answer gives no request id: %s", msg)
	out := logs()
	assert.Contains(t, out, "request_id="+m[1], "the log line is not under the id the client was given")
	assert.Contains(t, out, "input/output error", "the cause is not in the log")

	_, err := os.Stat(filepath.Join(root, "rapor.txt"))
	assert.True(t, os.IsNotExist(err), "a refused PUT landed: %v", err)
}

// A proxy's X-Request-Id is the id the refusal and the log line carry, so the
// proxy's log and filex's meet.
func TestDav_SnapshotRefusalKeepsTheCallersRequestID(t *testing.T) {
	logs := logged(t)
	ha := newHarness(t)
	ha.addStorage(t, "depo", false, false)
	srv := hnServer(t, ha)

	writehook.ConfigureOverwriteGuard(func(context.Context, int64, string) error {
		return syscall.EIO
	})
	t.Cleanup(func() { writehook.ConfigureOverwriteGuard(nil) })

	status, msg := hnDo(t, srv, http.MethodPut, hnPath("depo", "a.txt"), ha.adminEmail, ha.adminPass, "x",
		map[string]string{"X-Request-Id": "proxy-425-a"})
	require.Equal(t, http.StatusServiceUnavailable, status, msg)
	assert.Contains(t, msg, "request id proxy-425-a")
	assert.Contains(t, logs(), "request_id=proxy-425-a")
}
