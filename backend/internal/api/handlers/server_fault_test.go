package handlers_test

// A failure of the server's own is answered without its text (task #425).
// The text used to go out word for word: the version snapshot's refusal as
// "could not preserve the existing file: <err>", a driver's failure as
// "rename: <err>", and a driver's or a snapshot's error names the storage's
// place on the server's disk. The answer is now the catalogue's sentence, a
// code, and a request id; the cause is in the log under the same id.
//
// Break: put err.Error() back into writeSnapshotFailed's or writeDriverErr's
// answer (server_fault.go, manager_mutate.go) and the answer names the root.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	"github.com/brf-tech/filex/backend/internal/versioning"
)

// faultRoot is where a test's failing error says the storage lives on the
// server's disk: the words a client must never read.
const faultRoot = "/srv/filex-root-425"

// withVersionsFailingOnDisk wires a versioning service whose snapshot fails
// the way a local versions area does: an *fs.PathError naming the server's
// disk.
func withVersionsFailingOnDisk(d *api.Deps) {
	d.Versions = versioning.New(d.Store, func(int64) (storage.Driver, error) {
		return nil, &fs.PathError{Op: "open", Path: faultRoot + "/.filex-versions", Err: syscall.EIO}
	})
}

// assertServerFault checks one answer: the code, the upper-case wire code
// when there is one, a request id, no word of the cause - and the cause in
// the log under that id.
func assertServerFault(t *testing.T, raw []byte, code, upper string, logs func() string, cause ...string) {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body), "%s", raw)
	assert.Equal(t, code, body["error"], "%s", raw)
	if upper != "" {
		assert.Equal(t, upper, body["code"], "%s", raw)
	}
	assert.NotEmpty(t, body["message"], "the answer says nothing a person can read: %s", raw)
	id, _ := body["request_id"].(string)
	require.NotEmpty(t, id, "the answer gives no request id: %s", raw)
	for _, c := range cause {
		assert.NotContains(t, string(raw), c, "the cause reached the client")
	}
	out := logs()
	assert.Contains(t, out, "request_id="+id, "the log line is not under the id the client was given")
	for _, c := range cause {
		assert.Contains(t, out, c, "the cause is not in the log")
	}
}

// The explorer's upload over a file whose snapshot fails, and the staged
// commit, the two doors a person reaches most: 503 snapshot_failed, the file
// untouched, and no path of the server's in the answer.
func TestSnapshotRefusal_NamesNoPathOfTheServer(t *testing.T) {
	logs := captureLogs(t)
	f := newStagedFixtureWith(t, withVersionsFailingOnDisk)

	f.uploadMultipart(t, "precious.txt", []byte("MUST-SURVIVE"))
	code, body := f.uploadMultipartCode(t, "precious.txt", []byte("MUST-NOT-LAND"))
	require.Equal(t, http.StatusServiceUnavailable, code, body)
	assertServerFault(t, []byte(body), "snapshot_failed", "SNAPSHOT_FAILED", logs, faultRoot, "input/output error")

	f.uploadStaged(t, "doc.txt", []byte("ORIGINAL-STAYS"))
	status, out := f.commitStagedRaw(t, "doc.txt", []byte("REFUSED"))
	require.Equal(t, http.StatusServiceUnavailable, status, "%v", out)
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assertServerFault(t, raw, "snapshot_failed", "SNAPSHOT_FAILED", logs, faultRoot, "input/output error")
}

// brokenMove is the local disk whose Move fails the way a driver that wraps
// its own error does: the storage's key and the root it lives under in the
// text, and no *fs.PathError for clientErrText to strip.
type brokenMove struct {
	*local.Driver
	root string
}

func (d brokenMove) Move(_ context.Context, src, _ string) error {
	return fmt.Errorf("move %s: %w", filepath.Join(d.root, src), errors.New("the storage went away"))
}

// A driver's failure the server has no status for (500) is internal_error
// with a request id: neither the root nor the driver's words. A proxy's
// X-Request-Id is the id the answer and the log line carry.
func TestDriverFailure_NamesNoPathOfTheServer(t *testing.T) {
	logs := captureLogs(t)
	r := newRenameRig(t)
	r.file(t, "a.txt", "x")
	mh := handlers.NewManager(r.store, func(int64) (storage.Driver, error) {
		return brokenMove{Driver: r.spy.Driver, root: r.root}, nil
	})

	buf, err := json.Marshal(map[string]any{"path": "main://", "item": "main://a.txt", "name": "b.txt"})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/files/manager?action=rename", bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-Id", "proxy-425-b")
	rec := httptest.NewRecorder()
	mh.Mutate(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assertServerFault(t, rec.Body.Bytes(), "internal_error", "", logs, r.root, "the storage went away")
	assert.Contains(t, rec.Body.String(), `"request_id":"proxy-425-b"`)
	assert.Equal(t, "x", r.read(t, "a.txt"), "the file moved")
}
