package handlers_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// nodeHookStore runs a hook on GetNode of one node, once armed: the way a
// test puts something between a commit and its transfer.
type nodeHookStore struct {
	db.Store
	mu   sync.Mutex
	id   int64
	hook func(ctx context.Context, inner db.Store, id int64) (*model.Node, error)
}

func (s *nodeHookStore) arm(id int64, hook func(ctx context.Context, inner db.Store, id int64) (*model.Node, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.hook = id, hook
}

func (s *nodeHookStore) GetNode(ctx context.Context, id int64) (*model.Node, error) {
	s.mu.Lock()
	hook := s.hook
	armed := hook != nil && (s.id == 0 || s.id == id)
	s.mu.Unlock()
	if armed {
		return hook(ctx, s.Store, id)
	}
	return s.Store.GetNode(ctx, id)
}

func newHookedStagedFixture(t *testing.T) (*stagedFixture, *nodeHookStore) {
	t.Helper()
	var hooked *nodeHookStore
	f := newStagedFixtureWith(t, func(d *api.Deps) {
		hooked = &nodeHookStore{Store: d.Store}
		d.Store = hooked
	})
	return f, hooked
}

func (f *stagedFixture) beginAndPut(t *testing.T, name string, body []byte, order []int) string {
	t.Helper()
	const chunk = 4096
	total := int64(len(body))
	code, begun := f.begin(t, map[string]any{"path": "main://", "name": name, "size": total, "chunk_size": chunk})
	require.Equal(t, http.StatusOK, code, "begin: %v", begun)
	id := begun["id"].(string)
	for _, part := range order {
		off := int64(part) * chunk
		end := min(off+chunk, total)
		code, put := f.putChunk(t, id, off, end-off, total, body[off:end])
		require.Equal(t, http.StatusOK, code, "part %d: %v", part+1, put)
	}
	return id
}

func (f *stagedFixture) node(t *testing.T, id int64) *model.Node {
	t.Helper()
	n, err := f.store.GetNode(context.Background(), id)
	require.NoError(t, err)
	return n
}

// Task #283: parts sent in order are hashed as they land, so the commit has
// the file's digest without reading the file again, and parts sent out of
// order get theirs after the commit, in the background, before the file says
// "stored".
func TestStagedUpload_DigestWithoutReadingAtCommit(t *testing.T) {
	f := newStagedFixture(t)
	src := randomBytes(4096*3 + 100)

	t.Run("in order", func(t *testing.T) {
		id := f.beginAndPut(t, "in-order.bin", src, []int{0, 1, 2, 3})
		code, committed := f.commit(t, id)
		require.Equal(t, http.StatusAccepted, code, "%v", committed)
		require.Equal(t, sha256Hex(src), f.node(t, num(committed["node_id"])).SHA256,
			"the digest is known at the commit")
		require.Equal(t, "ok", f.waitForOp(t, num(committed["op_id"])))
		n := f.node(t, num(committed["node_id"]))
		require.Equal(t, model.TransferStateStored, n.TransferState)
		require.Equal(t, sha256Hex(src), n.SHA256)
	})

	t.Run("out of order", func(t *testing.T) {
		id := f.beginAndPut(t, "out-of-order.bin", src, []int{1, 0, 3, 2})
		code, committed := f.commit(t, id)
		require.Equal(t, http.StatusAccepted, code, "%v", committed)
		require.Equal(t, "ok", f.waitForOp(t, num(committed["op_id"])))
		n := f.node(t, num(committed["node_id"]))
		require.Equal(t, model.TransferStateStored, n.TransferState)
		require.Equal(t, sha256Hex(src), n.SHA256, "the digest computed after the commit is on the stored file")
		landed, err := os.ReadFile(filepath.Join(f.rootDir, "out-of-order.bin"))
		require.NoError(t, err)
		require.Equal(t, sha256Hex(src), sha256Hex(landed))
	})

	t.Run("a declared sha256 is checked against the running digest", func(t *testing.T) {
		code, begun := f.begin(t, map[string]any{
			"path": "main://", "name": "declared.bin", "size": int64(len(src)), "chunk_size": 4096,
			"hash": "sha256:" + sha256Hex([]byte("something else")),
		})
		require.Equal(t, http.StatusOK, code, "%v", begun)
		id := begun["id"].(string)
		for off := 0; off < len(src); off += 4096 {
			end := min(off+4096, len(src))
			code, _ := f.putChunk(t, id, int64(off), int64(end-off), int64(len(src)), src[off:end])
			require.Equal(t, http.StatusOK, code)
		}
		code, out := f.commit(t, id)
		require.Equal(t, http.StatusUnprocessableEntity, code, "%v", out)
	})
}

// A chunk whose body is slow to arrive holds no lock: the client's commit (or
// a retry of the chunk) is answered at once, and the late chunk is refused
// when it is finally read, instead of landing after the commit.
func TestStagedUpload_ASlowChunkDoesNotHoldTheSession(t *testing.T) {
	f := newStagedFixture(t)
	src := randomBytes(4096 * 2)
	id := f.beginAndPut(t, "slow.bin", src, []int{0, 1})

	// Part 1 again, its body held back.
	pr, pw := io.Pipe()
	req, err := http.NewRequest(http.MethodPut, f.srv.URL+"/api/files/upload/"+id, pr)
	require.NoError(t, err)
	req.Header.Set("Content-Range", fmt.Sprintf("bytes 0-4095/%d", len(src)))
	req.Header.Set("Content-Type", "application/octet-stream")
	slow := make(chan int, 1)
	go func() {
		resp, err := f.client.Do(req)
		if err != nil {
			slow <- -1
			return
		}
		_ = resp.Body.Close()
		slow <- resp.StatusCode
	}()
	_, err = pw.Write(src[:100])
	require.NoError(t, err)
	time.Sleep(200 * time.Millisecond)

	committed := make(chan int, 1)
	var opID atomic.Int64
	go func() {
		code, out := f.commit(t, id)
		opID.Store(num(out["op_id"]))
		committed <- code
	}()
	select {
	case code := <-committed:
		require.Equal(t, http.StatusAccepted, code)
	case <-time.After(10 * time.Second):
		_ = pw.CloseWithError(io.ErrUnexpectedEOF)
		t.Fatal("the commit waited for a chunk that was still arriving")
	}

	_, err = pw.Write(src[100:4096])
	require.NoError(t, err)
	require.NoError(t, pw.Close())
	select {
	case code := <-slow:
		require.Contains(t, []int{http.StatusConflict, http.StatusNotFound}, code,
			"a chunk read after the commit must not land")
	case <-time.After(30 * time.Second):
		t.Fatal("the slow chunk was never answered")
	}
	require.Equal(t, "ok", f.waitForOp(t, opID.Load()))
	landed, err := os.ReadFile(filepath.Join(f.rootDir, "slow.bin"))
	require.NoError(t, err)
	require.Equal(t, sha256Hex(src), sha256Hex(landed))
}

// Two uploads to one path: the second publishes over the first's row while
// the first is still being stored. The first transfer must not bind a digest
// to the row (before, it took the digest the row held by then: the other
// upload's, bound to this upload's bytes).
func TestStagedUpload_TheTransferBindsOnlyItsOwnDigest(t *testing.T) {
	f, hooked := newHookedStagedFixture(t)
	src := randomBytes(4096 + 10)
	id := f.beginAndPut(t, "contested.bin", src, []int{0, 1})
	other := sha256Hex([]byte("the other upload"))
	var once sync.Once
	hooked.arm(0, func(ctx context.Context, inner db.Store, nodeID int64) (*model.Node, error) {
		n, err := inner.GetNode(ctx, nodeID)
		if err != nil || n == nil || n.Name != "contested.bin" {
			return n, err
		}
		once.Do(func() {
			// Another upload's commit: its staged ETag and its digest.
			require.NoError(t, inner.UpdateNodeMeta(db.WithNodeDigest(ctx, other), nodeID, n.Size, n.Mime, "another-upload-1", time.Now()))
		})
		return inner.GetNode(ctx, nodeID)
	})
	code, committed := f.commit(t, id)
	require.Equal(t, http.StatusAccepted, code, "%v", committed)
	require.Equal(t, "ok", f.waitForOp(t, num(committed["op_id"])))
	hooked.arm(0, nil)
	n := f.node(t, num(committed["node_id"]))
	require.Equal(t, model.TransferStateStored, n.TransferState)
	require.NotEqual(t, other, n.SHA256, "another upload's digest bound to this upload's bytes")
	require.Empty(t, n.SHA256)
}

// A file deleted for good while its upload waits to be stored: the transfer
// ends quietly (no failed upload, no failure notification) and the session
// and its staging go at once.
func TestStagedUpload_AFileDeletedDuringItsTransferEndsQuietly(t *testing.T) {
	f, hooked := newHookedStagedFixture(t)
	src := randomBytes(4096 + 10)
	id := f.beginAndPut(t, "deleted.bin", src, []int{0, 1})
	hooked.arm(0, func(ctx context.Context, inner db.Store, nodeID int64) (*model.Node, error) {
		n, err := inner.GetNode(ctx, nodeID)
		if err == nil && n != nil && n.Name == "deleted.bin" {
			return nil, sql.ErrNoRows
		}
		return n, err
	})
	code, committed := f.commit(t, id)
	require.Equal(t, http.StatusAccepted, code, "%v", committed)
	require.Equal(t, "ok", f.waitForOp(t, num(committed["op_id"])))
	hooked.arm(0, nil)

	code, _ = f.status(t, id)
	require.Equal(t, http.StatusNotFound, code, "the session is gone")
	entries, _ := os.ReadDir(filepath.Join(f.dataDir, "uploads"))
	require.Empty(t, entries, "the staging is gone")
	_, err := os.Stat(filepath.Join(f.rootDir, "deleted.bin"))
	require.True(t, os.IsNotExist(err), "nothing was written for a deleted file")
}
