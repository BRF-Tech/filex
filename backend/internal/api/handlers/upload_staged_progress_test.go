package handlers_test

// Issue #144 - "upload speed and time left". The browser sends a large file in
// chunks into filex's staging area; the commit then copies the staged file into
// its storage, from the first byte to the last, a second time. On a NAS taking
// a 40 GB video that copy is minutes, and the row read a bare "Saving" over no
// number for all of them. The copy now counts its bytes, and the upload-commit
// op carries them on GET /api/files/ops/{id} - the row the browser polls -
// while it runs.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/testutil/opswait"
)

// halfwayWriterDriver takes the first half of a write, then waits for the test:
// a commit caught in the middle of copying the staged file into its storage.
type halfwayWriterDriver struct {
	writerDriver
	halfway chan struct{}
	release chan struct{}
	once    sync.Once
}

func (d *halfwayWriterDriver) Write(ctx context.Context, _ string, r io.Reader, size int64) error {
	head := make([]byte, size/2)
	if _, err := io.ReadFull(r, head); err != nil {
		return err
	}
	d.once.Do(func() { close(d.halfway) })
	select {
	case <-d.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	rest, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.written = true
	d.object = append(head, rest...)
	return nil
}

// progressOp reads one op row the way the browser's upload does.
func (f *stagedFixture) progressOp(t *testing.T, opID int64) map[string]any {
	t.Helper()
	resp, err := f.client.Get(fmt.Sprintf("%s/api/files/ops/%d", f.srv.URL, opID))
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	out := map[string]any{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out
}

// halfwayCommit is a staged upload of film.mov whose commit has written half
// of the file into its storage and waits there until `release` is called.
type halfwayCommit struct {
	f       *stagedFixture
	d       *halfwayWriterDriver
	opID    int64
	src     []byte
	total   int64
	release func()
}

func startHalfwayCommit(t *testing.T) halfwayCommit {
	t.Helper()
	d := &halfwayWriterDriver{halfway: make(chan struct{}), release: make(chan struct{})}
	f := newStagedFixtureWith(t, func(deps *api.Deps) {
		deps.StorageResolver = func(int64) (storage.Driver, error) { return d, nil }
	})
	// Registered after the fixture's own cleanups, so it runs before them: on a
	// failed assertion the worker is still parked in the write, and stopping
	// the queue would wait for ever.
	release := sync.OnceFunc(func() { close(d.release) })
	t.Cleanup(release)

	const chunk = 1 << 20
	src := randomBytes(3 << 20)
	total := int64(len(src))

	code, begun := f.begin(t, map[string]any{
		"path": "main://", "name": "film.mov", "size": total, "chunk_size": chunk,
	})
	require.Equal(t, http.StatusOK, code, "%v", begun)
	id := begun["id"].(string)
	for off := int64(0); off < total; off += chunk {
		end := min(off+chunk, total)
		code, put := f.putChunk(t, id, off, end-off, total, src[off:end])
		require.Equal(t, http.StatusOK, code, "%v", put)
	}

	code, committed := f.commit(t, id)
	require.Equal(t, http.StatusAccepted, code, "%v", committed)
	opID := num(committed["op_id"])

	select {
	case <-d.halfway:
	case <-time.After(opswait.Budget):
		t.Fatal("the commit never reached the storage")
	}
	return halfwayCommit{f: f, d: d, opID: opID, src: src, total: total, release: release}
}

func TestStagedCommit_ReportsTheCopysBytesWhileItRuns(t *testing.T) {
	c := startHalfwayCommit(t)
	f, d, opID, src, total, release := c.f, c.d, c.opID, c.src, c.total, c.release

	mid := f.progressOp(t, opID)
	assert.Equal(t, "running", mid["status"])
	assert.Equal(t, total, num(mid["bytes_total"]), "the size of the file being saved")
	assert.GreaterOrEqual(t, num(mid["bytes_done"]), total/2, "the bytes copied to the storage so far")
	assert.Less(t, num(mid["bytes_done"]), total, "half of the file still waits")

	release()
	require.Equal(t, "ok", f.waitForOp(t, opID))
	after := f.progressOp(t, opID)
	_, carries := after["bytes_total"]
	assert.False(t, carries, "a finished commit no longer carries live counters")

	d.mu.Lock()
	defer d.mu.Unlock()
	assert.Equal(t, sha256Hex(src), sha256Hex(d.object), "counting the copy changes no byte of it")
}

// The queue's listing names the file an upload commit writes (task #384). Its
// sources are the staged upload's id; a tray that draws the row of an upload
// it did not start - another tab's, the desktop app's - had nothing to call
// it but its kind.
func TestStagedCommit_TheListingNamesTheFileBeingSaved(t *testing.T) {
	c := startHalfwayCommit(t)

	resp, err := c.f.client.Get(c.f.srv.URL + "/api/files/ops")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var listed struct {
		Ops []map[string]any `json:"ops"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&listed))

	var row map[string]any
	for _, op := range listed.Ops {
		if num(op["id"]) == c.opID {
			row = op
		}
	}
	require.NotNil(t, row, "the running commit is listed: %v", listed.Ops)
	assert.Equal(t, "upload-commit", row["kind"])
	assert.Equal(t, "film.mov", row["target_path"], "the file being saved, not the staged upload's id")
	assert.Equal(t, c.total, num(row["bytes_total"]), "the listing carries the live counters too")

	c.release()
	require.Equal(t, "ok", c.f.waitForOp(t, c.opID))
}

// An S3-style storage reads every multipart part twice (hash, then send): the
// count must follow the file, not the reads, or "Saving" would run to 200%.
func TestStagedCommit_ASigningRewindIsNotCountedTwice(t *testing.T) {
	fake := newHashingPartDriver()
	f := newStagedFixtureWith(t, func(deps *api.Deps) {
		deps.StorageResolver = func(int64) (storage.Driver, error) { return fake, nil }
	})

	const clientChunk = 8 << 20
	src := randomBytes(12 << 20)
	total := int64(len(src))
	code, begun := f.begin(t, map[string]any{
		"path": "main://", "name": "film.mov", "size": total, "chunk_size": clientChunk,
	})
	require.Equal(t, http.StatusOK, code, "%v", begun)
	id := begun["id"].(string)
	for off := int64(0); off < total; off += clientChunk {
		end := min(off+clientChunk, total)
		code, put := f.putChunk(t, id, off, end-off, total, src[off:end])
		require.Equal(t, http.StatusOK, code, "%v", put)
	}

	// Watch the row while the parts go: the most it ever says is the file.
	code, committed := f.commit(t, id)
	require.Equal(t, http.StatusAccepted, code, "%v", committed)
	opID := num(committed["op_id"])
	deadline := time.Now().Add(opswait.Budget)
	for {
		row := f.progressOp(t, opID)
		if done := num(row["bytes_done"]); done >= 0 {
			require.LessOrEqual(t, done, total, "a rewind for the signer is not new bytes")
		}
		if s := row["status"]; s == "ok" || s == "failed" || s == "partial" {
			require.Equal(t, "ok", s, "%v", row)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the commit never finished: %v", row["status"])
		}
		time.Sleep(5 * time.Millisecond)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, sha256Hex(src), sha256Hex(fake.object))
}
