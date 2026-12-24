package handlers_test

// A file in parts is listed once all of them are in, before they are on the
// storage. The row, its "staged" and the upload that holds its bytes used to
// be written one after the other: a download in between got the old bytes of
// an overwritten file, or a 503 for a new one.

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// peekStore lets somebody else look right after the row is written.
type peekStore struct {
	db.Store
	armed atomic.Bool
	peek  func()
}

func (s *peekStore) look() {
	if s.armed.CompareAndSwap(true, false) {
		s.peek()
	}
}

func (s *peekStore) CreateNode(ctx context.Context, n *model.Node) (*model.Node, error) {
	out, err := s.Store.CreateNode(ctx, n)
	s.look()
	return out, err
}

func (s *peekStore) UpdateNodeMeta(ctx context.Context, id, size int64, mime, etag string, mtime time.Time) error {
	err := s.Store.UpdateNodeMeta(ctx, id, size, mime, etag, mtime)
	s.look()
	return err
}

func TestStagedPublish_ADownloadAtThatMomentGetsTheWholeFile(t *testing.T) {
	for _, over := range []bool{false, true} {
		t.Run(map[bool]string{false: "a new file", true: "an overwrite"}[over], func(t *testing.T) {
			st := &peekStore{}
			f := newStagedFixtureWith(t, func(d *api.Deps) {
				st.Store = d.Store
				d.Store = st
			})
			send := func(body []byte) int64 {
				total := int64(len(body))
				code, begun := f.begin(t, map[string]any{"path": "main://", "name": "seen.bin", "size": total, "chunk_size": 64 << 10})
				require.Equal(t, http.StatusOK, code, "begin: %v", begun)
				id := begun["id"].(string)
				chunk := num(begun["chunk_size"])
				for off := int64(0); off < total; off += chunk {
					end := min(off+chunk, total)
					code, put := f.putChunk(t, id, off, end-off, total, body[off:end])
					require.Equal(t, http.StatusOK, code, "put: %v", put)
				}
				st.armed.Store(st.peek != nil)
				code, done := f.commit(t, id)
				require.Equal(t, http.StatusAccepted, code, "commit: %v", done)
				return num(done["op_id"])
			}
			if over {
				f.waitForOp(t, send(randomBytes(90<<10)))
			}

			type answer struct {
				status int
				body   []byte
			}
			got := make(chan answer, 1)
			st.peek = func() {
				looked := make(chan struct{})
				go func() {
					defer close(looked)
					resp, err := f.client.Get(f.srv.URL + "/api/files/manager?action=download&path=" + url.QueryEscape("main://seen.bin"))
					if err != nil {
						got <- answer{}
						return
					}
					defer resp.Body.Close()
					b, _ := io.ReadAll(resp.Body)
					got <- answer{resp.StatusCode, b}
				}()
				// Answered now, or held back until the file is all there.
				select {
				case <-looked:
				case <-time.After(500 * time.Millisecond):
				}
			}
			body := randomBytes(200 << 10)
			op := send(body)
			select {
			case a := <-got:
				require.Equal(t, http.StatusOK, a.status, "%s", a.body[:min(len(a.body), 200)])
				require.True(t, string(body) == string(a.body), "%d bytes, not the %d that were sent", len(a.body), len(body))
			case <-time.After(20 * time.Second):
				t.Fatal("the download was never answered")
			}
			f.waitForOp(t, op)
			stored, err := os.ReadFile(filepath.Join(f.rootDir, "seen.bin"))
			require.NoError(t, err)
			require.True(t, string(body) == string(stored))
		})
	}
}
